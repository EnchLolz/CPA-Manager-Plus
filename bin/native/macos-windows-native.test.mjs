import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const shScript = path.join(repoRoot, 'bin/native/cpampctl.sh');
const ps1Script = path.join(repoRoot, 'bin/native/cpampctl.ps1');

test('bin/native/cpampctl.sh passes bash -n syntax check', () => {
  const res = spawnSync('bash', ['-n', shScript], { encoding: 'utf8' });
  assert.equal(res.status, 0, res.stderr || res.stdout);
});

test('bin/native/cpampctl.ps1 contains v2 mode, DataDir initialization, strong PID checks, and migrate-from-v1 safety contract', () => {
  const content = readFileSync(ps1Script, 'utf8');
  assert.match(content, /function Test-V2Mode/);
  assert.match(content, /cpamp-launcher\.exe/);
  assert.match(content, /--mode=native/);
  assert.match(content, /launcher\.stop/);
  assert.match(content, /launcher\.ready/);
  assert.match(content, /\$DataDir\s*=/);
  assert.match(content, /Ensure-PrivateDirectory -Path \$DataDir/);
  assert.match(content, /function Test-PathsOverlap/);
  assert.match(content, /function Test-ProcessBelongsToDir/);
  assert.match(content, /function Invoke-MigrateFromV1/);
  assert.match(content, /'migrate-from-v1'/);
  assert.match(content, /'--confirm'/);
  assert.match(content, /--from-cpa-dir is not supported/);
  assert.match(content, /--external-cpa-url is not supported/);
  assert.match(content, /migrate-from-v1-state\.json/);
  assert.match(content, /'upgrade-state'/);
  assert.match(content, /'upgrade-backups'/);
  assert.match(content, /Assert-NoReparsePointAncestors/);
  assert.match(content, /Invoke-CaptureNativeCommand/);
  assert.match(content, /Format-PowerShellSingleQuoted/);
  assert.match(content, /'upgrade',\s*'preflight'/);
  assert.match(content, /'upgrade',\s*'run'/);
  assert.match(content, /'upgrade',\s*'reconcile'/);
  assert.match(content, /\$reconcileObj\.preflight\.ready/);
  assert.match(content, /\$reconcileObj\.report\.recorded/);
  assert.match(content, /upgrade_reconcile_mismatch/);
  assert.match(content, /reconcile-pending/);
  const migrateBody = content.match(/function Invoke-MigrateFromV1 \{[\s\S]*?\nfunction Start-App/);
  assert.ok(migrateBody, 'Invoke-MigrateFromV1 block not found');
  assert.doesNotMatch(migrateBody[0], /Prepare-RuntimePaths/);
  assert.doesNotMatch(migrateBody[0], /upgrade cpa-import/);
  assert.doesNotMatch(migrateBody[0], /& \$invokeUpgrade \(@\('upgrade', 'verify'/);
  assert.doesNotMatch(content, /-IsDirectory/);
  assert.match(content, /\[System\.Management\.Automation\.Language\.NullString\]::Value/);
  assert.doesNotMatch(content, /\[System\.IO\.File\]::Move\(\$tmpPath,\s*\$evidencePath,\s*\$true\)/);
  assert.match(content, /StandardOutputEncoding\s*=\s*\$utf8NoBom/);
  assert.match(content, /StandardErrorEncoding\s*=\s*\$utf8NoBom/);
  assert.match(migrateBody[0], /Should-ManageExistingDirectory -Path \$targetDataDir/);
  const safeCheckIdx = migrateBody[0].indexOf('Assert-SafeRuntimeDirectory -Path $targetDataDir');
  const stoppingIdx = migrateBody[0].indexOf("-Status 'stopping_v1'");
  assert.ok(safeCheckIdx > 0 && stoppingIdx > safeCheckIdx, 'existing targetDataDir must be validated before stopping_v1');
  assert.match(migrateBody[0], /Write-Host "Target data directory: \$targetDataDir"/);
  assert.match(migrateBody[0], /desktop migrate-from-v1 completes via these External CPA CLI steps, not Upgrade UI Managed import/);
  assert.match(migrateBody[0], /\/console is an example control prefix - replace it with your own private canonical prefix before running verify; committed routes are protected after verify/);
  assert.match(migrateBody[0], /USAGE_DATA_DIR = \$qTarget; & \$qCtl start/);
  assert.match(migrateBody[0], /& \$qMgr access show --db-path \$qTargetDb/);
  assert.doesNotMatch(migrateBody[0], /& \$qCtl access show/);
  assert.doesNotMatch(migrateBody[0], /OPERATIONS\.txt/);
  assert.doesNotMatch(migrateBody[0], /<URL>|<KEY_FILE>|<YYYY-MM-DD>|<\.\.\.>/);
  assert.match(content, /'--cpa-version'/);
  assert.match(content, /--from-cpa-version \/ --cpa-version is not supported/);
  assert.match(content, /'--from-cpa-service'/);
  assert.match(content, /--from-cpa-service is not supported/);
  assert.match(content, /'--http-addr'/);
  assert.match(content, /--http-addr is not supported/);
  assert.match(content, /\$hasFromCpaVersion\s*=\s*\$true/);
  assert.match(content, /\$hasFromCpaService\s*=\s*\$true/);
  assert.match(content, /\$hasHttpAddr\s*=\s*\$true/);
});

test('macOS cpampctl.sh resolves bin/cpamp-launcher, starts/stops non-root, and generates valid LaunchAgent plist', { skip: process.platform !== 'darwin' }, () => {
  const tmpDir = mkdtempSync(path.join(os.tmpdir(), 'cpamp-darwin-native-'));
  try {
    const homeDir = path.join(tmpDir, 'home');
    const binDir = path.join(homeDir, 'bin');
    const plistDir = path.join(tmpDir, 'LaunchAgents');
    mkdirSync(binDir, { recursive: true });
    mkdirSync(plistDir, { recursive: true });

    const ctlPath = path.join(homeDir, 'cpampctl');
    copyFileSync(shScript, ctlPath);
    chmodSync(ctlPath, 0o755);

    const argsFile = path.join(tmpDir, 'launcher-args.txt');
    const fakeLauncher = path.join(binDir, 'cpamp-launcher');
    writeFileSync(
      fakeLauncher,
      [
        '#!/usr/bin/env bash',
        'set -euo pipefail',
        `printf "%s\\n" "$@" >"${argsFile}"`,
        'mkdir -p "${CPAMP_RUN_DIR}"',
        'for comp_spec in "runtime-supervisor:cpamp-runtime-supervisor" "manager:cpamp" "ingress:cpamp-ingress"; do',
        '  comp="${comp_spec%%:*}"; bin_name="${comp_spec#*:}"',
        `  "${binDir}/\${bin_name}" >/dev/null 2>&1 </dev/null &`,
        '  child_pid=$!',
        '  sleep 0.1',
        '  printf "pid=%s\\nstart=%s\\ncommand=%s\\n" "${child_pid}" "$(ps -o lstart= -p "${child_pid}" | awk \'{$1=$1;print}\')" "$(ps -o args= -p "${child_pid}" | awk \'{$1=$1;print}\')" >"${CPAMP_RUN_DIR}/${comp}.pid"',
        'done',
        'touch "${CPAMP_RUN_DIR}/launcher.ready"',
        "trap 'kill -9 $(jobs -p) 2>/dev/null || true; exit 0' TERM INT",
        'while true; do sleep 0.2; done',
        '',
      ].join('\n'),
    );
    chmodSync(fakeLauncher, 0o755);

    // Create stub v2 binaries so is_v2_mode auto-detects v2
    for (const name of ['cpamp', 'cpamp-ingress', 'cpamp-runtime-supervisor']) {
      const p = path.join(binDir, name);
      writeFileSync(p, '#!/usr/bin/env bash\ntrap "exit 0" TERM INT\nwhile true; do sleep 0.2; done\n');
      chmodSync(p, 0o755);
    }

    // 1. Test install --no-launchctl generating valid LaunchAgent plist XML
    const installOut = execFileSync(
      'bash',
      [ctlPath, 'install', '--home', homeDir, '--plist-dir', plistDir, '--no-launchctl'],
      { encoding: 'utf8' },
    );
    assert.match(installOut, /Installed macOS LaunchAgent:/);

    const plistPath = path.join(plistDir, 'io.cpamp.native.plist');
    assert.equal(existsSync(plistPath), true);
    const plistXml = readFileSync(plistPath, 'utf8');
    assert.match(plistXml, /<key>Label<\/key>\s*<string>io\.cpamp\.native<\/string>/);
    assert.match(plistXml, /<string>--mode=native<\/string>/);
    assert.match(plistXml, /cpamp-launcher<\/string>/);

    const plutilRes = spawnSync('plutil', ['-lint', plistPath], { encoding: 'utf8' });
    assert.equal(plutilRes.status, 0, plutilRes.stderr || plutilRes.stdout);

    // 2. Test non-root v2 start / status / stop using bin/cpamp-launcher
    const env = { ...process.env, CPAMP_HOME: homeDir, CPAMP_STARTUP_TIMEOUT_SEC: '10' };
    try {
      const startOut = execFileSync('bash', [ctlPath, 'start'], { env, encoding: 'utf8' });
      assert.match(startOut, /started with PID/);
      const recordedArgs = readFileSync(argsFile, 'utf8');
      assert.match(recordedArgs, /--mode=native/);
      assert.match(recordedArgs, /--home=/);

      const statusOut = execFileSync('bash', [ctlPath, 'status'], { env, encoding: 'utf8' });
      assert.match(statusOut, /is running with PID/);

      // Removing a child PID file must report degraded (exit 1) even if launcher.ready exists
      rmSync(path.join(homeDir, 'run', 'ingress.pid'), { force: true });
      const degradedRes = spawnSync('bash', [ctlPath, 'status'], { env, encoding: 'utf8' });
      assert.equal(degradedRes.status, 1, degradedRes.stdout + degradedRes.stderr);

      const stopOut = execFileSync('bash', [ctlPath, 'stop'], { env, encoding: 'utf8' });
      assert.match(stopOut, /stopped/);
    } finally {
      spawnSync('bash', [ctlPath, 'stop'], { env, encoding: 'utf8' });
    }
  } finally {
    rmSync(tmpDir, { force: true, recursive: true });
  }
});

test('macOS cpampctl.sh migrate-from-v1 enforces path/JSON contracts and keeps upgrade-bundle private and unpolluted', { skip: process.platform !== 'darwin' }, () => {
  const tmpDir = mkdtempSync(path.join(os.tmpdir(), 'cpamp-darwin-migrate-'));
  try {
    const fromDir = path.join(tmpDir, 'v1 home');
    const homeDir = path.join(tmpDir, 'v2 home');
    const binDir = path.join(homeDir, 'bin');
    mkdirSync(fromDir, { recursive: true });
    mkdirSync(binDir, { recursive: true });

    const ctlPath = path.join(homeDir, 'cpampctl');
    copyFileSync(shScript, ctlPath);
    chmodSync(ctlPath, 0o755);

    const logFile = path.join(tmpDir, 'upgrade-calls.log');
    const argvLogFile = path.join(tmpDir, 'upgrade-argv.jsonl');
    const fakeManager = path.join(binDir, 'cpamp');
    writeFileSync(
      fakeManager,
      [
        '#!/usr/bin/env bash',
        'set -euo pipefail',
        `printf "%s\\n" "$*" >>"${logFile}"`,
        `python3 -c 'import json, sys; open(sys.argv[1], "a").write(json.dumps(sys.argv[2:]) + "\\n")' "${argvLogFile}" "$@"`,
        'sub="${2:-}"',
        'bundle=""',
        'args=("$@")',
        'for ((i=0; i<${#args[@]}; i++)); do',
        '  if [ "${args[$i]}" = "--bundle" ] && [ $((i+1)) -lt ${#args[@]} ]; then',
        '    bundle="${args[$((i+1))]}"',
        '  fi',
        'done',
        'case "${sub}" in',
        '  preflight)',
        '    if [ "${CPAMP_TEST_PREFLIGHT_STDERR:-0}" = "1" ]; then',
        '      echo "diagnostic warning on stderr" >&2',
        '    fi',
        '    if [ "${CPAMP_TEST_PREFLIGHT_BLOCKED:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"ready":false,"blocked":[{"check":"source_ownership","code":"source_missing","message":"missing source"}]}\'',
        '      exit 1',
        '    fi',
        '    if [ "${CPAMP_TEST_PREFLIGHT_MALFORMED:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"nested":{"ready":true}}\'',
        '      exit 0',
        '    fi',
        '    if [ "${CPAMP_TEST_PREFLIGHT_DUPKEY:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"ready":false,"ready":true}\'',
        '      exit 0',
        '    fi',
        '    if [ "${CPAMP_TEST_PREFLIGHT_NAN:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"ready":true,"score":NaN}\'',
        '      exit 0',
        '    fi',
        '    printf "%s\\n" \'{"ready":true,"checks":[]}\'',
        '    ;;',
        '  run)',
        '    if [ -n "${bundle}" ] && [ -e "${bundle}" ] && [ ! -f "${bundle}/manifest.json" ]; then',
        '      echo "upgrade: the existing backup does not verify: lstat ${bundle}/manifest.json: no such file or directory" >&2',
        '      exit 1',
        '    fi',
        '    if [ -n "${bundle}" ]; then',
        '      mkdir -p "${bundle}"',
        '      printf "{}\\n" >"${bundle}/manifest.json"',
        '    fi',
        '    ;;',
        '  reconcile)',
        '    if [ "${CPAMP_TEST_RECONCILE_MISMATCH:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"preflight":{"ready":true,"checks":[]},"report":{"recorded":false},"error":"mismatch","errorCode":"upgrade_reconcile_mismatch"}\'',
        '      exit 1',
        '    fi',
        '    if [ "${CPAMP_TEST_RECONCILE_FLAT_INVALID:-0}" = "1" ]; then',
        '      printf "%s\\n" \'{"ready":true,"recorded":true}\'',
        '      exit 0',
        '    fi',
        '    printf "%s\\n" \'{"preflight":{"ready":true,"checks":[]},"report":{"recorded":true}}\'',
        '    ;;',
        '  external-connect | verify)',
        '    printf "%s\\n" \'{"ok":true}\'',
        '    ;;',
        '  *)',
        '    echo "unexpected upgrade subcommand: ${sub}" >&2',
        '    exit 2',
        '    ;;',
        'esac',
        '',
      ].join('\n'),
    );
    chmodSync(fakeManager, 0o755);
    const noConfirmRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir],
      { encoding: 'utf8' },
    );
    assert.notEqual(noConfirmRes.status, 0);
    assert.match(noConfirmRes.stderr, /requires --confirm/);

    // 2. Refuses unsupported --from-cpa-dir and --external-cpa-url fail-closed
    const cpaDirRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir, '--from-cpa-dir', path.join(tmpDir, 'cpa'), '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(cpaDirRes.status, 0);
    assert.match(cpaDirRes.stderr, /--from-cpa-dir is not supported/);

    const extUrlRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir, '--external-cpa-url', 'http://127.0.0.1:8317', '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(extUrlRes.status, 0);
    assert.match(extUrlRes.stderr, /--external-cpa-url is not supported/);

    // 3. Refuses overlapping source and target paths
    const overlapRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', homeDir, '--home', homeDir, '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(overlapRes.status, 0);
    assert.match(overlapRes.stderr, /Refusing overlapping/);

    // 4. --dry-run runs preflight only and does not stop running 1.x PID
    const runDir = path.join(fromDir, 'run');
    mkdirSync(runDir, { recursive: true });
    const pidFile = path.join(runDir, 'cpamp.pid');
    writeFileSync(pidFile, `${process.pid}\n`);
    const dryRunRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir, '--dry-run'],
      { encoding: 'utf8' },
    );
    assert.equal(dryRunRes.status, 0, dryRunRes.stderr || dryRunRes.stdout);
    assert.match(dryRunRes.stdout, /Dry-run preflight completed/);

    // 5. --confirm with unverified running PID fails closed without killing
    const conflictRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir, '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(conflictRes.status, 0);
    assert.match(conflictRes.stderr, /could not be strongly verified/);

    // 6. Clean --confirm migration succeeds with paths containing spaces, pre-existing 0700 data dir, and preflight stderr noise
    rmSync(pidFile, { force: true });
    mkdirSync(path.join(homeDir, 'data'), { recursive: true, mode: 0o700 });
    chmodSync(path.join(homeDir, 'data'), 0o700);
    writeFileSync(logFile, '');
    writeFileSync(argvLogFile, '');
    const scratchDir = path.join(tmpDir, 'scratch space');
    mkdirSync(scratchDir, { recursive: true, mode: 0o700 });
    chmodSync(scratchDir, 0o700);
    const out = execFileSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', homeDir, '--scratch-dir', scratchDir, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, CPAMP_TEST_PREFLIGHT_STDERR: '1' } },
    );
    const expectedTargetDataDir = path.join(realpathSync(homeDir), 'data');
    assert.match(out, /Manager data copy-in and reconciliation from 1\.x to v2 completed/);
    assert.match(out, new RegExp(`Target data directory: ${expectedTargetDataDir.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`));
    assert.match(out, /Backup bundle: /);
    assert.match(out, /Migration state: /);
    assert.match(out, /desktop migrate-from-v1 completes via these External CPA CLI steps, not Upgrade UI Managed import/);
    assert.match(out, /\/console is an example control prefix — replace it with your own private canonical prefix before running verify; committed routes are protected after verify/);
    assert.match(out, /upgrade external-connect/);
    assert.doesNotMatch(out, /upgrade cpa-import/);
    assert.doesNotMatch(out, /<[A-Za-z0-9_-]+>/);
    assert.match(out, /--scratch-dir '/);
    assert.match(out, /upgrade verify .*--control-base-path \/console/);
    assert.match(out, /'[^']*v2 home\/bin\/cpamp' upgrade external-connect/);
    assert.equal(existsSync(path.join(homeDir, 'OPERATIONS.txt')), false);
    assert.equal(existsSync(path.join(expectedTargetDataDir, 'OPERATIONS.txt')), false);
    const extCmdLine = out.split('\n').find((line) => line.includes('upgrade external-connect'))?.trim();
    const verifyCmdLine = out.split('\n').find((line) => line.includes('upgrade verify'))?.trim();
    assert.ok(extCmdLine, 'printed external-connect command missing');
    assert.ok(verifyCmdLine, 'printed verify command missing');
    writeFileSync(argvLogFile, '');
    execFileSync('bash', ['-c', extCmdLine], { encoding: 'utf8' });
    execFileSync('bash', ['-c', verifyCmdLine], { encoding: 'utf8' });
    const contArgvs = readFileSync(argvLogFile, 'utf8')
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    assert.equal(contArgvs.length, 2);
    assert.equal(contArgvs[0][0], 'upgrade');
    assert.equal(contArgvs[0][1], 'external-connect');
    assert.ok(contArgvs[0].includes('--scratch-dir'));
    assert.ok(contArgvs[0].some((a) => a.endsWith('/v1 home')));
    assert.ok(contArgvs[0].some((a) => a.endsWith('/v2 home/data')));
    assert.ok(contArgvs[0].some((a) => a.endsWith('/v2 home/upgrade-backups/upgrade-bundle')));
    assert.ok(contArgvs[0].some((a) => a.endsWith('/scratch space')));
    assert.equal(contArgvs[1][0], 'upgrade');
    assert.equal(contArgvs[1][1], 'verify');
    assert.ok(contArgvs[1].includes('--control-base-path'));
    assert.ok(contArgvs[1].includes('/console'));
    assert.ok(contArgvs[1].some((a) => a.endsWith('/scratch space')));

    const calls = readFileSync(logFile, 'utf8').trim().split('\n');
    assert.equal(calls.length, 5);
    assert.match(calls[0], /^upgrade preflight --legacy .* --target-dir .* --bundle .* --scratch-dir .* --json$/);
    assert.match(calls[1], /^upgrade run --legacy .* --target .* --bundle .* --scratch-dir /);
    assert.match(calls[2], /^upgrade reconcile --legacy .* --target .* --bundle .* --json --scratch-dir /);


    // 6b. Custom USAGE_DATA_DIR with spaces prints exact Target data directory and executable Bash continuation commands
    const customDataParent = path.join(tmpDir, 'custom data root');
    const customDataHome = path.join(tmpDir, 'v2 custom data home');
    const customTargetData = path.join(customDataParent, 'target data');
    mkdirSync(path.join(customDataHome, 'bin'), { recursive: true });
    mkdirSync(customDataParent, { recursive: true, mode: 0o700 });
    chmodSync(customDataParent, 0o700);
    copyFileSync(shScript, path.join(customDataHome, 'cpampctl'));
    chmodSync(path.join(customDataHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(customDataHome, 'bin', 'cpamp'));
    chmodSync(path.join(customDataHome, 'bin', 'cpamp'), 0o755);
    const customOut = execFileSync(
      'bash',
      [path.join(customDataHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', customDataHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, USAGE_DATA_DIR: customTargetData } },
    );
    const expectedCustomDataDir = path.join(realpathSync(customDataParent), 'target data');
    assert.match(customOut, new RegExp(`Target data directory: ${expectedCustomDataDir.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`));
    assert.match(customOut, /USAGE_DATA_DIR='[^']*\/target data' '[^']*\/cpampctl' start/);
    assert.match(customOut, /USAGE_DATA_DIR='[^']*\/target data' '[^']*\/cpampctl' access show/);
    assert.doesNotMatch(customOut, /<[A-Za-z0-9_-]+>/);
    assert.equal(existsSync(path.join(customDataHome, 'OPERATIONS.txt')), false);
    assert.equal(existsSync(path.join(expectedCustomDataDir, 'OPERATIONS.txt')), false);
    const customExtCmd = customOut.split('\n').find((line) => line.includes('upgrade external-connect'))?.trim();
    const customVerifyCmd = customOut.split('\n').find((line) => line.includes('upgrade verify'))?.trim();
    assert.ok(customExtCmd && customVerifyCmd, 'custom USAGE_DATA_DIR continuation commands missing');
    writeFileSync(argvLogFile, '');
    execFileSync('bash', ['-c', customExtCmd], { encoding: 'utf8' });
    execFileSync('bash', ['-c', customVerifyCmd], { encoding: 'utf8' });
    const customArgvs = readFileSync(argvLogFile, 'utf8')
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    assert.equal(customArgvs.length, 2);
    assert.ok(customArgvs[0].includes(expectedCustomDataDir));
    assert.ok(customArgvs[1].includes(expectedCustomDataDir));
    assert.ok(customArgvs[1].includes('/console'));
    const stateFile = path.join(homeDir, 'upgrade-state', 'migrate-from-v1-state.json');
    const bundleParent = path.join(homeDir, 'upgrade-backups');
    const bundleDir = path.join(bundleParent, 'upgrade-bundle');
    assert.equal(existsSync(stateFile), true);
    assert.equal(existsSync(path.join(bundleDir, 'migrate-from-v1-state.json')), false);
    assert.equal(existsSync(path.join(bundleDir, 'manifest.json')), true);
    const state = JSON.parse(readFileSync(stateFile, 'utf8'));
    assert.equal(state.status, 'reconciled');
    assert.match(state.bundleDir, /upgrade-backups\/upgrade-bundle$/);
    assert.match(state.stateDir, /upgrade-state$/);

    // 7. Reconcile mismatch records reconcile-pending and exits non-zero with shell-quoted acknowledge instructions
    const mismatchHome = path.join(tmpDir, 'v2 mismatch');
    mkdirSync(path.join(mismatchHome, 'bin'), { recursive: true });
    copyFileSync(shScript, path.join(mismatchHome, 'cpampctl'));
    chmodSync(path.join(mismatchHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(mismatchHome, 'bin', 'cpamp'));
    chmodSync(path.join(mismatchHome, 'bin', 'cpamp'), 0o755);
    const mismatchRes = spawnSync(
      'bash',
      [path.join(mismatchHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', mismatchHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, CPAMP_TEST_RECONCILE_MISMATCH: '1' } },
    );
    assert.equal(mismatchRes.status, 1);
    assert.match(mismatchRes.stderr, /upgrade_reconcile_mismatch/);
    assert.match(mismatchRes.stderr, /repeat --acknowledge per affected day/);
    assert.match(mismatchRes.stderr, /'[^']*v2 mismatch\/bin\/cpamp' upgrade reconcile .* --acknowledge 'YYYY-MM-DD'/);
    assert.doesNotMatch(mismatchRes.stderr, /<YYYY-MM-DD>/);
    const mismatchState = JSON.parse(
      readFileSync(path.join(mismatchHome, 'upgrade-state', 'migrate-from-v1-state.json'), 'utf8'),
    );
    assert.equal(mismatchState.status, 'reconcile-pending');
    // 8. Non-contract flat reconcile JSON or malformed preflight JSON fails closed
    const invalidJsonHome = path.join(tmpDir, 'v2-invalid-json');
    mkdirSync(path.join(invalidJsonHome, 'bin'), { recursive: true });
    copyFileSync(shScript, path.join(invalidJsonHome, 'cpampctl'));
    chmodSync(path.join(invalidJsonHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(invalidJsonHome, 'bin', 'cpamp'));
    chmodSync(path.join(invalidJsonHome, 'bin', 'cpamp'), 0o755);
    const flatRes = spawnSync(
      'bash',
      [path.join(invalidJsonHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', invalidJsonHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, CPAMP_TEST_RECONCILE_FLAT_INVALID: '1' } },
    );
    assert.equal(flatRes.status, 1);
    assert.equal(
      JSON.parse(readFileSync(path.join(invalidJsonHome, 'upgrade-state', 'migrate-from-v1-state.json'), 'utf8')).status,
      'failed',
    );

    // 9. Blocked preflight fails closed, records failed state, and does not leave empty data/backup dirs behind
    const blockedHome = path.join(tmpDir, 'v2-blocked');
    mkdirSync(path.join(blockedHome, 'bin'), { recursive: true });
    copyFileSync(shScript, path.join(blockedHome, 'cpampctl'));
    chmodSync(path.join(blockedHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(blockedHome, 'bin', 'cpamp'));
    chmodSync(path.join(blockedHome, 'bin', 'cpamp'), 0o755);
    const blockedRes = spawnSync(
      'bash',
      [path.join(blockedHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', blockedHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, CPAMP_TEST_PREFLIGHT_BLOCKED: '1' } },
    );
    assert.equal(blockedRes.status, 1);
    assert.equal(existsSync(path.join(blockedHome, 'data')), false);
    assert.equal(existsSync(path.join(blockedHome, 'upgrade-backups')), false);
    const blockedState = JSON.parse(
      readFileSync(path.join(blockedHome, 'upgrade-state', 'migrate-from-v1-state.json'), 'utf8'),
    );
    assert.equal(blockedState.status, 'failed');

    // 10. Pre-existing polluted bundle without manifest fails closed without deleting existing directory
    const pollutedHome = path.join(tmpDir, 'v2-polluted');
    mkdirSync(path.join(pollutedHome, 'bin'), { recursive: true });
    const pollutedBundle = path.join(pollutedHome, 'upgrade-backups', 'upgrade-bundle');
    mkdirSync(pollutedBundle, { recursive: true });
    writeFileSync(path.join(pollutedBundle, 'marker.txt'), 'keep');
    copyFileSync(shScript, path.join(pollutedHome, 'cpampctl'));
    chmodSync(path.join(pollutedHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(pollutedHome, 'bin', 'cpamp'));
    chmodSync(path.join(pollutedHome, 'bin', 'cpamp'), 0o755);
    const pollutedRes = spawnSync(
      'bash',
      [path.join(pollutedHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', pollutedHome, '--confirm'],
      { encoding: 'utf8' },
    );
    assert.equal(pollutedRes.status, 1);
    assert.equal(existsSync(path.join(pollutedBundle, 'marker.txt')), true);

    // 11. Raw symlink passed to --from-dir is refused before dereferencing
    const symlinkFrom = path.join(tmpDir, 'v1-symlink');
    symlinkSync(fromDir, symlinkFrom);
    const symlinkRes = spawnSync(
      'bash',
      [ctlPath, 'migrate-from-v1', '--from-dir', symlinkFrom, '--home', homeDir, '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(symlinkRes.status, 0);
    assert.match(symlinkRes.stderr, /Refusing symlinked/);

    // 12. Existing target data dir with group/world permissions (0755) is refused
    const looseHome = path.join(tmpDir, 'v2-loose-data');
    mkdirSync(path.join(looseHome, 'bin'), { recursive: true });
    mkdirSync(path.join(looseHome, 'data'), { recursive: true, mode: 0o755 });
    chmodSync(path.join(looseHome, 'data'), 0o755);
    copyFileSync(shScript, path.join(looseHome, 'cpampctl'));
    chmodSync(path.join(looseHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(looseHome, 'bin', 'cpamp'));
    chmodSync(path.join(looseHome, 'bin', 'cpamp'), 0o755);
    const looseRes = spawnSync(
      'bash',
      [path.join(looseHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', looseHome, '--confirm'],
      { encoding: 'utf8' },
    );
    assert.notEqual(looseRes.status, 0);
    assert.match(looseRes.stderr, /group\/world permissions/);
    assert.equal(existsSync(path.join(looseHome, 'upgrade-state')), false);

    // 13. Strict JSON rejects malformed, duplicate-key, and NaN preflight output
    for (const flag of ['CPAMP_TEST_PREFLIGHT_MALFORMED', 'CPAMP_TEST_PREFLIGHT_DUPKEY', 'CPAMP_TEST_PREFLIGHT_NAN']) {
      const badJsonHome = path.join(tmpDir, `v2-${flag}`);
      mkdirSync(path.join(badJsonHome, 'bin'), { recursive: true });
      copyFileSync(shScript, path.join(badJsonHome, 'cpampctl'));
      chmodSync(path.join(badJsonHome, 'cpampctl'), 0o755);
      copyFileSync(fakeManager, path.join(badJsonHome, 'bin', 'cpamp'));
      chmodSync(path.join(badJsonHome, 'bin', 'cpamp'), 0o755);
      const badRes = spawnSync(
        'bash',
        [path.join(badJsonHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', badJsonHome, '--confirm'],
        { encoding: 'utf8', env: { ...process.env, [flag]: '1' } },
      );
      assert.equal(badRes.status, 1, `${flag} should fail closed`);
      assert.equal(
        JSON.parse(readFileSync(path.join(badJsonHome, 'upgrade-state', 'migrate-from-v1-state.json'), 'utf8')).status,
        'failed',
      );
    }

    // 14. Missing/unusable python3 fails closed before stopping v1 or writing state
    const noPyHome = path.join(tmpDir, 'v2-no-python');
    const brokenPyBin = path.join(tmpDir, 'broken-py-bin');
    mkdirSync(path.join(noPyHome, 'bin'), { recursive: true });
    mkdirSync(brokenPyBin, { recursive: true });
    writeFileSync(path.join(brokenPyBin, 'python3'), '#!/bin/sh\nexit 127\n');
    chmodSync(path.join(brokenPyBin, 'python3'), 0o755);
    copyFileSync(shScript, path.join(noPyHome, 'cpampctl'));
    chmodSync(path.join(noPyHome, 'cpampctl'), 0o755);
    copyFileSync(fakeManager, path.join(noPyHome, 'bin', 'cpamp'));
    chmodSync(path.join(noPyHome, 'bin', 'cpamp'), 0o755);
    const noPyRes = spawnSync(
      'bash',
      [path.join(noPyHome, 'cpampctl'), 'migrate-from-v1', '--from-dir', fromDir, '--home', noPyHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, PATH: `${brokenPyBin}:${process.env.PATH}` } },
    );
    assert.notEqual(noPyRes.status, 0);
    assert.match(noPyRes.stderr, /requires a working python3/);
    assert.equal(existsSync(path.join(noPyHome, 'upgrade-state')), false);

    // Exercise a real APFS alias, including a destination that does not exist yet.
    const physicalSource = realpathSync(fromDir);
    const dataVolumeAlias = `/System/Volumes/Data${physicalSource}`;
    if (existsSync(dataVolumeAlias)) {
      const aliasTarget = path.join(dataVolumeAlias, 'nested-v2');
      const firmRes = spawnSync(
        'bash',
        [ctlPath, 'migrate-from-v1', '--from-dir', physicalSource, '--home', aliasTarget, '--confirm'],
        { encoding: 'utf8', env: { ...process.env, CPAMP_MANAGER_BIN: fakeManager } },
      );
      assert.equal(firmRes.status, 1);
      assert.match(firmRes.stderr, /Refusing overlapping physical/);
      assert.equal(existsSync(path.join(fromDir, 'nested-v2')), false);
    }

    const migrationArgs = ['migrate-from-v1', '--from-dir', fromDir, '--home', homeDir];
    writeFileSync(logFile, '');
    const newline = spawnSync('bash', [ctlPath, 'migrate-from-v1', '--from-dir', `${fromDir}\n`, '--home', homeDir, '--dry-run'], { encoding: 'utf8' });
    assert.equal(newline.status, 1);
    assert.match(newline.stderr, /control characters/);

    const caseHome = path.join(tmpDir, 'v2-case-overlap');
    const overlap = spawnSync(
      'bash', [ctlPath, 'migrate-from-v1', '--from-dir', fromDir, '--home', caseHome, '--confirm'],
      { encoding: 'utf8', env: { ...process.env, CPAMP_MANAGER_BIN: fakeManager, USAGE_DATA_DIR: path.join(caseHome, 'UPGRADE-STATE', 'data') } },
    );
    assert.equal(overlap.status, 1);
    assert.match(overlap.stderr, /Refusing overlapping physical/);
    assert.equal(existsSync(caseHome), false);

    const filePath = path.join(tmpDir, 'not-a-directory');
    writeFileSync(filePath, 'existing file');
    const invalidScratch = spawnSync('bash', [ctlPath, ...migrationArgs, '--scratch-dir', path.join(filePath, 'child'), '--dry-run'], { encoding: 'utf8' });
    assert.equal(invalidScratch.status, 1);
    assert.match(invalidScratch.stderr, /unable to verify physical path separation/);
    assert.equal(readFileSync(logFile, 'utf8'), '', 'unsafe paths must be rejected before invoking Manager');
  } finally {
    rmSync(tmpDir, { force: true, recursive: true });
  }
});

test('macOS cpampctl.sh escapes XML special characters (&) in LaunchAgent plist and passes plutil -lint', { skip: process.platform !== 'darwin' }, () => {
  const tmpDir = mkdtempSync(path.join(os.tmpdir(), 'cpamp-darwin-xml-'));
  try {
    const homeDir = path.join(tmpDir, 'A&B <Home>');
    const binDir = path.join(homeDir, 'bin');
    const plistDir = path.join(tmpDir, 'LaunchAgents');
    mkdirSync(binDir, { recursive: true });
    mkdirSync(plistDir, { recursive: true });

    const ctlPath = path.join(homeDir, 'cpampctl');
    copyFileSync(shScript, ctlPath);
    chmodSync(ctlPath, 0o755);

    const fakeLauncher = path.join(binDir, 'cpamp-launcher');
    writeFileSync(fakeLauncher, '#!/usr/bin/env bash\nexit 0\n');
    chmodSync(fakeLauncher, 0o755);

    execFileSync(
      'bash',
      [ctlPath, 'install', '--home', homeDir, '--plist-dir', plistDir, '--label', 'io.cpamp.a&b', '--no-launchctl'],
      { encoding: 'utf8' },
    );

    const plistPath = path.join(plistDir, 'io.cpamp.a&b.plist');
    assert.equal(existsSync(plistPath), true);
    const plistXml = readFileSync(plistPath, 'utf8');
    assert.match(plistXml, /io\.cpamp\.a&amp;b/);
    assert.match(plistXml, /A&amp;B &lt;Home&gt;/);

    const plutilRes = spawnSync('plutil', ['-lint', plistPath], { encoding: 'utf8' });
    assert.equal(plutilRes.status, 0, plutilRes.stderr || plutilRes.stdout);
  } finally {
    rmSync(tmpDir, { force: true, recursive: true });
  }
});
