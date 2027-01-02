import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { parse as parseYaml } from 'yaml';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

const compareVersions = (left, right) => {
  const parts = (value) => value.split('-')[0].split('.').map((part) => Number(part));
  const [major, minor, patch] = parts(left);
  const [otherMajor, otherMinor, otherPatch] = parts(right);
  return major - otherMajor || minor - otherMinor || patch - otherPatch;
};

const expectAtLeast = (version, floor, label) => {
  expect(version, `${label} must declare a pinned version`).toMatch(/^\d+\.\d+(?:\.\d+)?$/);
  expect(
    compareVersions(version, floor),
    `${label}: ${version} must be at least ${floor}`
  ).toBeGreaterThanOrEqual(0);
};

const workflowDir = path.join(repoRoot, '.github', 'workflows');
const readWorkflow = (name) => readFileSync(path.join(workflowDir, name), 'utf8');
const pullRequestTemplate = readFileSync(
  path.join(repoRoot, '.github', 'pull_request_template.md'),
  'utf8'
);
const dependabotConfig = readFileSync(path.join(repoRoot, '.github', 'dependabot.yml'), 'utf8');
const telegramScript = readFileSync(
  path.join(repoRoot, 'bin', 'release', 'send-telegram-release.sh'),
  'utf8'
);

const externalActions = (workflow) =>
  [...workflow.matchAll(/^\s*uses:\s*([^\s#]+)@([^\s#]+)/gm)]
    .map(([, action, ref]) => ({ action, ref }))
    .filter(({ action }) => !action.startsWith('./'));

const jobBlock = (workflow, jobName) => {
  const lines = workflow.split('\n');
  const start = lines.findIndex((line) => line === `  ${jobName}:`);
  if (start === -1) throw new Error(`Missing workflow job: ${jobName}`);
  const relativeEnd = lines.slice(start + 1).findIndex((line) => /^  \S/.test(line));
  const end = relativeEnd === -1 ? lines.length : start + 1 + relativeEnd;
  return lines.slice(start + 1, end).join('\n');
};

const stepBlock = (job, stepName) => {
  const lines = job.split('\n');
  const start = lines.findIndex((line) => line === `      - name: ${stepName}`);
  if (start === -1) throw new Error(`Missing workflow step: ${stepName}`);
  const relativeEnd = lines.slice(start + 1).findIndex((line) => /^      - /.test(line));
  const end = relativeEnd === -1 ? lines.length : start + 1 + relativeEnd;
  return lines.slice(start, end).join('\n');
};

describe('GitHub Actions workflow integrity', () => {
  it('pins every external action to a full commit SHA', () => {
    const workflowFiles = readdirSync(workflowDir).filter((file) => /\.ya?ml$/.test(file));
    const actions = workflowFiles.flatMap((file) => externalActions(readWorkflow(file)));

    expect(actions.length).toBeGreaterThan(0);
    for (const { action, ref } of actions) {
      expect(ref, `${action} must be pinned to a 40-character commit SHA`).toMatch(
        /^[0-9a-f]{40}$/
      );
    }
  });

  it('retargets non-dev pull requests without executing contributor code', () => {
    const workflow = readWorkflow('main-promotion.yml');
    const parsed = parseYaml(workflow);
    const targetJob = jobBlock(workflow, 'retarget');

    expect(workflow).toContain('pull_request_target:');
    expect(workflow).toContain('branches-ignore:');
    expect(workflow).toMatch(
      /branches-ignore:\s*\n\s+- dev\s*\n\s+- v2\s*\n\s+- v2-governance\s*\n\s+- maint\/1\.14/
    );
    expect(parsed.on.pull_request_target['branches-ignore']).toEqual([
      'dev',
      'v2',
      'v2-governance',
      'maint/1.14',
    ]);
    expect(workflow).toContain("github.event.pull_request.base.ref != 'dev'");
    expect(workflow).toContain("github.event.pull_request.base.ref != 'v2'");
    expect(workflow).toContain("github.event.pull_request.base.ref != 'v2-governance'");
    expect(workflow).toContain("github.event.pull_request.base.ref != 'maint/1.14'");
    expect(workflow).toContain(
      'github.event.pull_request.head.repo.full_name != github.repository'
    );
    expect(targetJob).toContain('PR_TARGET_APP_ID');
    expect(targetJob).toContain('PR_TARGET_PRIVATE_KEY');
    expect(targetJob).toContain('permission-pull-requests: write');
    expect(targetJob).toContain('const targetsV2 = current.base.ref === "v2";');
    expect(targetJob).toContain('const targetsV2Governance = current.base.ref === "v2-governance";');
    expect(targetJob).toContain('const targetsMaint114 = current.base.ref === "maint/1.14";');
    expect(targetJob).toContain(
      'targetsDev || targetsV2 || targetsV2Governance || targetsMaint114 || isDevPromotion'
    );
    expect(targetJob).toContain('github.rest.pulls.update');
    expect(targetJob).toContain('base: "dev"');
    expect(targetJob).not.toContain('actions/checkout@');
    expect(targetJob).not.toContain('github.event.pull_request.head.sha');
  });

  it('executes main-promotion retarget script accurately across allowed, disallowed, and stale-event cases', async () => {
    const workflow = parseYaml(readWorkflow('main-promotion.yml'));
    const retargetStep = workflow.jobs.retarget.steps.find(
      (step) => step.name === 'Retarget pull request to dev'
    );
    expect(retargetStep?.with?.script).toBeTypeOf('string');

    const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
    const runScript = new AsyncFunction('github', 'context', 'core', retargetStep.with.script);

    const invoke = async ({
      payloadBase,
      currentBase,
      headRepo = 'cpamp-hq/cpamp',
      headRef = 'feat/test',
    }) => {
      const updates = [];
      const infos = [];
      const notices = [];
      const failures = [];
      const github = {
        rest: {
          pulls: {
            async get({ owner, repo, pull_number }) {
              expect({ owner, repo, pull_number }).toEqual({
                owner: 'cpamp-hq',
                repo: 'cpamp',
                pull_number: 1374,
              });
              return {
                data: {
                  base: { ref: currentBase },
                  head: { ref: headRef, repo: { full_name: headRepo } },
                },
              };
            },
            async update(params) {
              updates.push(params);
              return { data: { base: { ref: params.base } } };
            },
          },
        },
      };
      const context = {
        repo: { owner: 'cpamp-hq', repo: 'cpamp' },
        payload: {
          pull_request: {
            number: 1374,
            base: { ref: payloadBase ?? currentBase },
          },
        },
      };
      const core = {
        info: (msg) => infos.push(msg),
        notice: (msg) => notices.push(msg),
        setFailed: (msg) => failures.push(msg),
      };

      await runScript(github, context, core);
      return { updates, infos, notices, failures };
    };

    for (const tc of [
      { name: 'dev target', currentBase: 'dev' },
      { name: 'v2 target', currentBase: 'v2' },
      { name: 'v2-governance target', currentBase: 'v2-governance' },
      { name: 'maint/1.14 target', currentBase: 'maint/1.14' },
      {
        name: 'same-repo dev -> main promotion',
        currentBase: 'main',
        headRef: 'dev',
        headRepo: 'cpamp-hq/cpamp',
      },
      {
        name: 'stale payload already retargeted to maint/1.14',
        payloadBase: 'feat/unknown',
        currentBase: 'maint/1.14',
      },
      {
        name: 'stale payload already retargeted to v2-governance',
        payloadBase: 'feat/unknown',
        currentBase: 'v2-governance',
      },
      {
        name: 'stale payload already retargeted to v2',
        payloadBase: 'feat/unknown',
        currentBase: 'v2',
      },
      {
        name: 'stale payload already retargeted to dev',
        payloadBase: 'feat/unknown',
        currentBase: 'dev',
      },
    ]) {
      const res = await invoke(tc);
      expect(res.updates, tc.name).toEqual([]);
      expect(res.failures, tc.name).toEqual([]);
      expect(res.infos.length, tc.name).toBeGreaterThan(0);
    }

    for (const tc of [
      {
        name: 'fork dev -> main',
        currentBase: 'main',
        headRef: 'dev',
        headRepo: 'external-fork/cpamp',
      },
      {
        name: 'non-dev -> main',
        currentBase: 'main',
        headRef: 'feat/hotfix',
        headRepo: 'cpamp-hq/cpamp',
      },
      {
        name: 'v2 -> main disallowed',
        currentBase: 'main',
        headRef: 'v2',
        headRepo: 'cpamp-hq/cpamp',
      },
      {
        name: 'maint/1.14 -> main disallowed',
        currentBase: 'main',
        headRef: 'maint/1.14',
        headRepo: 'cpamp-hq/cpamp',
      },
      { name: 'feature/foo target branch', currentBase: 'feature/foo', headRef: 'feat/child' },
    ]) {
      const res = await invoke(tc);
      expect(res.failures, tc.name).toEqual([]);
      expect(res.updates, tc.name).toEqual([
        { owner: 'cpamp-hq', repo: 'cpamp', pull_number: 1374, base: 'dev' },
      ]);
      expect(res.notices.length, tc.name).toBe(1);
    }
  });

  it('documents dev, v2, v2-governance, and maint/1.14 as supported pull request targets', () => {
    expect(pullRequestTemplate).toContain('Community and 1.x maintenance PRs must target `dev`');
    expect(pullRequestTemplate).toContain('`maint/1.14`');
    expect(pullRequestTemplate).toContain('`v2`');
    expect(pullRequestTemplate).toContain('`v2-governance`');
  });

  it('keeps the main promotion check on the pull request merge commit', () => {
    const workflow = readWorkflow('main-promotion.yml');
    const promotionJob = jobBlock(workflow, 'verify-source');

    expect(workflow).toContain('pull_request:');
    expect(workflow).toContain('- main');
    expect(promotionJob).toContain('name: Verify dev promotion source');
    expect(promotionJob).toContain("if: github.event_name == 'pull_request'");
    expect(promotionJob).toContain('HEAD_REPOSITORY');
    expect(promotionJob).toContain('HEAD_REF');
    expect(promotionJob).toContain('main accepts promotions only from');
  });

  it('reruns pull request checks after an automated base change', () => {
    const workflow = readWorkflow('pr-check.yml');
    const trigger = workflow.slice(0, workflow.indexOf('\npermissions:'));

    expect(trigger).toContain('pull_request:');
    expect(trigger).toContain('types:');
    expect(trigger).toContain('- edited');
  });

  it('keeps Required checks free of the removed Docs job', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const workflowText = readWorkflow('pr-check.yml');

    // Docs moved to cpamp-hq/docs: this repository no longer builds them, so
    // neither the workflow nor the classification may schedule a Docs job.
    expect(workflow.jobs.docs).toBeUndefined();
    expect(workflowText).not.toContain('npm run docs:build');
    expect(workflowText).not.toContain('needs.docs.result');
  });

  it('always calls the security workflow and waits for it in Required checks', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const security = parseYaml(readWorkflow('security.yml'));

    expect(workflow.jobs.security.uses).toBe('./.github/workflows/security.yml');
    expect(workflow.jobs.security.if).toBeUndefined();
    expect(workflow.jobs.security['continue-on-error']).toBeUndefined();
    expect(workflow.jobs.required.needs).toContain('security');
    expect(workflow.jobs.required.if).toBe('always()');
    expect(security.on).toHaveProperty('workflow_call');
    expect(security.on).toHaveProperty('schedule');
    expect(security.on).toHaveProperty('workflow_dispatch');
  });

  it.each(['success', 'failure', 'cancelled', 'skipped', '', undefined])(
    'only passes Required checks when Dependency Security succeeds (%s)',
    (securityResult) => {
      const workflow = parseYaml(readWorkflow('pr-check.yml'));
      const step = workflow.jobs.required.steps.find(
        (candidate) => candidate.name === 'Verify applicable checks'
      );
      expect(step.env.SECURITY_RESULT).toBe('${{ needs.security.result }}');
      const env = {
        ...process.env,
        ...Object.fromEntries(Object.keys(step.env).map((key) => [key, 'skipped'])),
      };
      if (securityResult === undefined) delete env.SECURITY_RESULT;
      else env.SECURITY_RESULT = securityResult;

      const result = spawnSync('bash', ['-c', step.run], { env, encoding: 'utf8' });
      expect(result.error).toBeUndefined();
      if (securityResult === 'success') expect(result.status, result.stderr).toBe(0);
      else expect(result.status).not.toBe(0);
    }
  );

  it('scans every Go module for the six shipped target platforms', () => {
    const security = parseYaml(readWorkflow('security.yml'));
    const goJob = security.jobs.go;
    const npmJob = security.jobs.npm;

    // v2 ships linux/amd64 + linux/arm64 images, darwin/amd64 + darwin/arm64
    // native archives and windows/amd64 native and portability builds, so the
    // standard-library audit keeps the complete six-target matrix.
    expect(goJob.strategy.matrix.goos).toEqual(['linux', 'darwin', 'windows']);
    expect(goJob.strategy.matrix.goarch).toEqual(['amd64', 'arm64']);
    expect(goJob.steps.find((step) => step.name === 'Setup Go').with).toEqual({
      'go-version-file': 'apps/manager-server/go.mod',
      'cache-dependency-path':
        'apps/manager-server/go.sum\napps/ingress/go.mod\napps/runtime-supervisor/go.sum\n',
    });
    const scan = goJob.steps.find((step) => step.name === 'Scan application dependencies');
    expect(scan.env.GOOS).toBe('${{ matrix.goos }}');
    expect(scan.env.GOARCH).toBe('${{ matrix.goarch }}');
    expect(scan.env.CGO_ENABLED).toBe('0');

    const npmAudit = npmJob.steps.find(
      (step) => step.name === 'Audit all workspace dependencies'
    );
    expect(npmAudit.run).toBe('npm audit --package-lock-only --ignore-scripts');
    expectAtLeast(
      npmJob.steps.find((step) => step.name === 'Setup Node.js').with['node-version'],
      '22.23.4',
      'security.yml npm node-version'
    );
  });

  it('scans every Go module and fails the Go audit when any module reports a finding', () => {
    const security = parseYaml(readWorkflow('security.yml'));
    const scan = security.jobs.go.steps.find(
      (step) => step.name === 'Scan application dependencies'
    );
    const stubDir = mkdtempSync(path.join(tmpdir(), 'govulncheck-stub-'));
    const logFile = path.join(stubDir, 'invocations.log');
    writeFileSync(
      path.join(stubDir, 'govulncheck'),
      [
        '#!/bin/sh',
        'set -eu',
        'echo "$PWD" >> "$GOVULNCHECK_LOG"',
        'if [ -n "$GOVULNCHECK_FAIL_SUFFIX" ]; then',
        '  case "$PWD" in',
        '    *"$GOVULNCHECK_FAIL_SUFFIX") echo "Vulnerability found" >&2; exit 3;;',
        '  esac',
        'fi',
        'exit 0',
        '',
      ].join('\n'),
      { mode: 0o755 }
    );

    const runScan = (failSuffix) => {
      rmSync(logFile, { force: true });
      const result = spawnSync('bash', ['-c', scan.run], {
        cwd: repoRoot,
        encoding: 'utf8',
        env: {
          ...process.env,
          PATH: `${stubDir}:${process.env.PATH}`,
          GOVULNCHECK_LOG: logFile,
          GOVULNCHECK_FAIL_SUFFIX: failSuffix,
          GOOS: 'linux',
          GOARCH: 'amd64',
          CGO_ENABLED: '0',
        },
      });
      return {
        ...result,
        scanned: existsSync(logFile)
          ? readFileSync(logFile, 'utf8').trim().split('\n').filter(Boolean)
          : [],
      };
    };

    try {
      const passing = runScan('');
      expect(passing.error).toBeUndefined();
      expect(passing.status, passing.stderr).toBe(0);
      expect(passing.scanned.map((dir) => path.relative(repoRoot, dir))).toEqual([
        'apps/manager-server',
        'apps/ingress',
        'apps/runtime-supervisor',
      ]);

      const failing = runScan('apps/ingress');
      expect(failing.status).not.toBe(0);
      expect(failing.scanned.map((dir) => path.relative(repoRoot, dir))).toEqual([
        'apps/manager-server',
        'apps/ingress',
      ]);
    } finally {
      rmSync(stubDir, { recursive: true, force: true });
    }
  });

  it('pins the Go and Node security baselines in manifests, images and CI', () => {
    const workflows = readdirSync(workflowDir).filter((file) => /\.ya?ml$/.test(file));
    const readRepoFile = (relative) => readFileSync(path.join(repoRoot, relative), 'utf8');
    const goDirective = (module) =>
      readRepoFile(`apps/${module}/go.mod`).match(/^go (\d+\.\d+\.\d+)$/m)?.[1];

    const goVersions = {};
    for (const module of ['manager-server', 'ingress', 'runtime-supervisor']) {
      goVersions[module] = goDirective(module);
      expectAtLeast(goVersions[module], '1.26.12', `apps/${module}/go.mod go directive`);
    }
    // The toolchain must not fork: setup-go reads the manifest, the images bake
    // the Dockerfile version, so all three manifests and all three build stages
    // have to agree exactly (the floors above only stop downgrades).
    expect(new Set(Object.values(goVersions)).size, JSON.stringify(goVersions)).toBe(1);
    for (const module of ['manager-server', 'runtime-supervisor']) {
      const requirement = readRepoFile(`apps/${module}/go.mod`).match(
        /golang\.org\/x\/sys v(\d+\.\d+\.\d+)/
      );
      expect(requirement, `${module} must require golang.org/x/sys`).toBeTruthy();
      expectAtLeast(requirement[1], '0.44.0', `${module} golang.org/x/sys`);
    }

    expectAtLeast(readRepoFile('.nvmrc').trim(), '24.22.1', '.nvmrc');
    const dockerfileText = readRepoFile('Dockerfile');
    expectAtLeast(
      dockerfileText.match(/node:(\d+\.\d+\.\d+)-alpine/)?.[1],
      '22.23.4',
      'Dockerfile node base'
    );
    expect(dockerfileText, 'Dockerfile').not.toContain('golang:1.24');
    expect(dockerfileText, 'Dockerfile').not.toMatch(/node:\d+-alpine/);

    const imageGoMatches = [...dockerfileText.matchAll(/golang:(\d+\.\d+\.\d+)-alpine/g)].map(
      (match) => match[1]
    );
    expect(imageGoMatches.length).toBeGreaterThanOrEqual(3);
    for (const version of imageGoMatches) {
      expectAtLeast(version, '1.26.12', 'Dockerfile golang base');
    }
    expect(new Set(imageGoMatches).size, JSON.stringify(imageGoMatches)).toBe(1);
    expect(
      imageGoMatches[0],
      'build images must match the module Go directive'
    ).toBe(Object.values(goVersions)[0]);

    for (const file of workflows) {
      const text = readWorkflow(file);
      for (const match of text.matchAll(/(?:node|go)-version:\s*'([^']+)'/g)) {
        // An unpinned major such as '24' or '22' would silently float the
        // toolchain, so every pin has to carry a patch version.
        expect(match[1], `${file} ${match[0]}`).toMatch(/^\d+\.\d+\.\d+$/);
      }
      for (const match of text.matchAll(/^\s*GO_VERSION:\s*'([^']+)'/gm)) {
        expectAtLeast(match[1], '1.26.12', `${file} GO_VERSION`);
      }
      for (const match of text.matchAll(/^\s*NODE_VERSION:\s*'([^']+)'/gm)) {
        expectAtLeast(match[1], '22.23.4', `${file} NODE_VERSION`);
      }
    }
  });

  it('installs the Go toolchain before any job runs the Go-dependent repo tests', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const repoTestStep = /^npm run test(?::repo)?$/m;
    let checkedJobs = 0;

    for (const [name, job] of Object.entries(workflow.jobs)) {
      if (!Array.isArray(job.steps)) continue;
      const testIndex = job.steps.findIndex((step) => repoTestStep.test(step.run ?? ''));
      if (testIndex < 0) continue;
      checkedJobs += 1;
      const setupIndex = job.steps.findIndex((step) => /^actions\/setup-go@/.test(step.uses ?? ''));
      expect(setupIndex, `${name} must install Go`).toBeGreaterThanOrEqual(0);
      expect(setupIndex, `${name} must install Go before ${job.steps[testIndex].name}`).toBeLessThan(
        testIndex
      );
      // The repo tests read the module manifests through `go mod edit -json`, so
      // the setup has to be driven by a manifest rather than a floating major.
      expect(job.steps[setupIndex].with['go-version-file']).toMatch(/^apps\/.*\/go\.mod$/);
      for (const [index, step] of job.steps.entries()) {
        if (!/^go\s/.test((step.run ?? '').trim())) continue;
        expect(index, `${name} ${step.name} runs go`).toBeGreaterThan(setupIndex);
      }
    }

    expect(checkedJobs).toBeGreaterThan(0);
  });

  it('runs the design token check in Frontend after npm ci and Lint and before Test', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const steps = workflow.jobs.frontend.steps;
    const installIndex = steps.findIndex(
      (step) => step.name === 'Install dependencies' && step.run === 'npm ci'
    );
    const lintIndex = steps.findIndex(
      (step) => step.name === 'Lint' && step.run === 'npm run lint'
    );
    const checkTokensIndex = steps.findIndex((step) => step.name === 'Check design tokens');
    const testIndex = steps.findIndex(
      (step) => step.name === 'Test web and frontend contracts' && step.run.includes('npm run test:web')
    );

    expect(installIndex).toBeGreaterThanOrEqual(0);
    expect(lintIndex).toBeGreaterThan(installIndex);
    expect(checkTokensIndex).toBeGreaterThan(lintIndex);
    expect(steps[checkTokensIndex].run).toBe('npm run check:design-tokens');
    expect(testIndex).toBeGreaterThan(checkTokensIndex);
  });

  it('locks the dependency versions that close the known advisories', () => {
    const lock = JSON.parse(readFileSync(path.join(repoRoot, 'package-lock.json'), 'utf8'));
    const locked = (name) => lock.packages[`node_modules/${name}`]?.version;
    const atLeast = (name, minimum) => {
      const version = locked(name);
      expect(version, name).toBeTruthy();
      const [major, minor, patch] = version.split('.').map(Number);
      const [minMajor, minMinor, minPatch] = minimum.split('.').map(Number);
      expect(
        major - minMajor || minor - minMinor || patch - minPatch,
        `${name}@${version} must be at least ${minimum}`
      ).toBeGreaterThanOrEqual(0);
    };

    // zod < 4.6.6 exhausts memory while validating oversized arrays
    // (GHSA-mrhx-c7xc-m3w5). It is a dev-only peer of eslint-plugin-react-hooks,
    // but the workspace audit gates every PR, so the lock must stay above it.
    atLeast('zod', '4.6.6');
    // The runtime and build stack the workspace audit covers.
    atLeast('axios', '1.23.0');
    // GHSA-2rq8-3rm6-2w8f & GHSA-qhgm-jj2j-75wj (react-router / react-router-dom <= 7.18.4)
    // and GHSA-ghv9-86vm-4v8m (cross-spawn <= 7.0.6).
    atLeast('cross-spawn', '7.1.2');
    atLeast('react-router', '7.18.7');
    atLeast('react-router-dom', '7.18.7');
    atLeast('vite', '8.1.6');
    atLeast('vite-plugin-singlefile', '2.3.4');
    atLeast('vitest', '4.1.12');

    // Advisories published after v1.14.10: follow-redirects inbound-header leak
    // (GHSA-mrwp-f3q8-3g9p, patched 1.16.2). The docs site that carried the
    // VitePress build Vite copy (GHSA-8g5g-mxqh-grgj) moved to cpamp-hq/docs,
    // so it is no longer part of this workspace lock.
    atLeast('follow-redirects', '1.16.2');
    expect(locked('vitepress')).toBeUndefined();

    // Keep the typescript-eslint minimatch override at or above 11.0.31;
    // eslint's own minimatch 3 line, which filelist, jake and ejs still need,
    // must stay untouched.
    expectAtLeast(
      lock.packages['node_modules/@typescript-eslint/typescript-estree/node_modules/minimatch']
        ?.version,
      '11.0.31',
      'typescript-estree minimatch'
    );
    expect(locked('minimatch')).toMatch(/^3\./);

    // GHSA-rfgr-cjwv-66j6 (semver 6.0.0 - 6.3.1 || 7.0.0 - 7.8.5 ReDoS in range parsing).
    const semverEntries = Object.entries(lock.packages).filter(
      ([pkgPath]) => pkgPath === 'node_modules/semver' || pkgPath.endsWith('/node_modules/semver')
    );
    expect(semverEntries.length, 'locked semver entries').toBeGreaterThan(0);
    for (const [pkgPath, entry] of semverEntries) {
      const version = entry?.version;
      expect(version, `${pkgPath} must declare a pinned version`).toMatch(/^\d+\.\d+\.\d+$/);
      const major = Number(version.split('.')[0]);
      if (major === 6) {
        expectAtLeast(version, '6.3.2', pkgPath);
      } else {
        expectAtLeast(version, '7.8.6', pkgPath);
      }
    }
  });

  it('runs Supervisor verification through classification and the required-check aggregate', () => {
    const workflow = readWorkflow('pr-check.yml');
    const scopeJob = jobBlock(workflow, 'changes');
    const supervisorJob = jobBlock(workflow, 'runtime-supervisor');
    const supervisorWindowsJob = jobBlock(workflow, 'runtime-supervisor-windows');
    const requiredJob = jobBlock(workflow, 'required');

    expect(scopeJob).toContain(
      'runtime_supervisor: ${{ steps.classify.outputs.runtime_supervisor }}'
    );
    expect(supervisorJob).toContain("if: needs.changes.outputs.runtime_supervisor == 'true'");
    expect(supervisorJob).toContain('working-directory: apps/runtime-supervisor');
    expect(supervisorJob).toContain('cache-dependency-path: apps/runtime-supervisor/go.mod');
    expect(supervisorJob).toContain('run: go test ./...');
    expect(supervisorJob).toContain('name: Test deterministic Runtime prepare and staging');
    for (const testName of [
      'TestSourceResolvesOnlyExactOfficialReleaseAsset',
      'TestSourceBoundsMetadataAndArchiveAndVerifiesDigest',
      'TestStoreStagesOnlyExactExecutableWithExactIdentity',
      'TestStoreReusesOnlyVerifiedImmutableFinalStageAcrossReopen',
    ]) {
      expect(supervisorJob).toContain(testName);
    }
    expect(supervisorJob).toContain('run: go vet ./...');
    for (const target of ['linux/amd64', 'linux/arm64', 'windows/amd64']) {
      expect(supervisorJob).toContain(target);
    }
    expect(supervisorJob).toContain('CGO_ENABLED=0');
    expect(supervisorJob).toContain('go build -trimpath');
    expect(supervisorJob).toContain(
      'run: go test ./bin/ci/runtime-boundary/main.go ./bin/ci/runtime-boundary/main_test.go'
    );
    expect(supervisorJob).toContain('run: go run ./bin/ci/runtime-boundary/main.go');
    expect(supervisorWindowsJob).toContain('name: Runtime Supervisor (Windows)');
    expect(supervisorWindowsJob).toContain(
      "if: needs.changes.outputs.runtime_supervisor == 'true'"
    );
    expect(supervisorWindowsJob).toContain('runs-on: windows-latest');
    expect(supervisorWindowsJob).toContain('working-directory: apps/runtime-supervisor');
    expect(supervisorWindowsJob).toContain(
      "go test ./internal/selection -run '^TestSelectionStoreAcceptsPlatformNativeDirectoryPermissions$' -count=1"
    );
    expect(requiredJob).toContain('- runtime-supervisor');
    expect(requiredJob).toContain('- runtime-supervisor-windows');
    expect(requiredJob).toContain(
      "RUNTIME_SUPERVISOR_RESULT: ${{ needs['runtime-supervisor'].result }}"
    );
    expect(requiredJob).toContain(
      "RUNTIME_SUPERVISOR_WINDOWS_RESULT: ${{ needs['runtime-supervisor-windows'].result }}"
    );
    expect(requiredJob).toContain('"Runtime Supervisor:${RUNTIME_SUPERVISOR_RESULT}"');
    expect(requiredJob).toContain(
      '"Runtime Supervisor (Windows):${RUNTIME_SUPERVISOR_WINDOWS_RESULT}"'
    );
  });

  it('runs default CPA v8 Compose and Runtime lifecycle E2E checks across docker-build and runtime-e2e', () => {
    const prWorkflow = readWorkflow('pr-check.yml');
    const dockerJob = jobBlock(prWorkflow, 'docker-build');
    const runtimeE2EJob = jobBlock(prWorkflow, 'runtime-e2e');
    const lifecycleCondition = "if: needs.changes.outputs.runtime_lifecycle == 'true'";
    const dockerLifecycleSteps = dockerJob
      .split(/^      - name: /m)
      .slice(1)
      .filter((step) => step.includes(lifecycleCondition));

    expect(dockerLifecycleSteps.map((step) => step.split('\n')[0])).toEqual([
      'Build CPAMP full image',
      'Run normal default CPA v8 Compose smoke',
      'Run slim runtime CPA acquisition smoke',
      'Run single-public-port Runtime smoke',
    ]);
    expect(dockerLifecycleSteps[1]).toContain('python3 bin/ci/runtime-v8-default-smoke.py');
    expect(dockerLifecycleSteps[2]).toContain('python3 bin/ci/runtime-slim-acquire-smoke.py');
    expect(dockerLifecycleSteps[3]).toContain('run: bin/ci/runtime12-docker-smoke.sh');
    const runtimeE2ESteps = runtimeE2EJob
      .split(/^      - name: /m)
      .slice(1)
      .map((step) => step.split('\n')[0]);
    expect(runtimeE2ESteps).toEqual([
      'Checkout code',
      'Set up Docker Buildx',
      'Build CPAMP slim image',
      'Build CPAMP full image',
      'Run signed-slot self-update and rollback smoke',
      'Reject unsupported CPA v8 architecture without fallback',
      'Run Runtime failure-behavior E2E',
      'Run Runtime activation and rollback E2E',
      'Run Runtime secret and state segmentation E2E',
      'Run Runtime Phase1 exit E2E',
    ]);
    const rejectStep = stepBlock(runtimeE2EJob, 'Reject unsupported CPA v8 architecture without fallback');
    expect(rejectStep).toContain('--platform linux/riscv64 --target cpa-v8-download');
    // The refusal must still exercise the architecture check, so the build
    // carries valid identity instead of failing the early identity guard.
    expect(rejectStep).toContain('--build-arg VERSION=ci');
    expect(rejectStep).toContain('--build-arg SOURCE_COMMIT=${{ github.sha }}');
    expect(rejectStep).toContain(
      'unsupported official CPA v8 target: linux/riscv64 (no v7 fallback)'
    );
    const failureE2E = runtimeE2EJob.indexOf('run: bin/ci/runtime14-failure-e2e.sh');
    const activationE2E = runtimeE2EJob.indexOf('run: bin/ci/runtime17-activation-e2e.sh');
    const segmentationE2E = runtimeE2EJob.indexOf('run: bin/ci/runtime18-secret-state-e2e.sh');
    const exitE2E = runtimeE2EJob.indexOf('run: bin/ci/runtime19-phase1-exit-e2e.sh');

    expect(failureE2E).toBeGreaterThan(-1);
    expect(activationE2E).toBeGreaterThan(failureE2E);
    expect(segmentationE2E).toBeGreaterThan(activationE2E);
    expect(exitE2E).toBeGreaterThan(segmentationE2E);
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME14_PORT: '18317'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME14_SKIP_BUILD: 'true'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME17_PORT: '18317'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME17_SKIP_BUILD: 'true'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME18_PORT: '18317'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME18_SKIP_BUILD: 'true'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME19_PORT: '18317'");
    expect(runtimeE2EJob).toContain("CPAMP_RUNTIME19_SKIP_BUILD: 'true'");
    expect(dockerJob).not.toContain('continue-on-error');
    expect(runtimeE2EJob).not.toContain('continue-on-error');
    expect(
      existsSync(path.join(repoRoot, 'bin', 'ci', 'runtime19-phase1-exit-e2e.sh'))
    ).toBe(true);
  });

  it('passes fail-closed image identity to every Docker build caller', () => {
    const imageDockerfiles = ['Dockerfile'];
    const mergeCommit = '${{ github.sha }}';
    const readYaml = (relative) => parseYaml(readFileSync(path.join(repoRoot, relative), 'utf8'));
    const stepsOf = (parsed) => Object.values(parsed.jobs).flatMap((job) => job.steps ?? []);
    const imageBuilds = (parsed) =>
      stepsOf(parsed).filter((step) => step.with && imageDockerfiles.includes(step.with.file));

    // PR images compile the checked-out merge commit, so the stamp must be
    // github.sha: the PR head SHA names different bytes when the base moved.
    const pullRequest = readYaml('.github/workflows/pr-check.yml');
    const dockerBuilds = imageBuilds(pullRequest);
    expect(dockerBuilds.map((step) => [step.with.file, step.with.target])).toEqual([
      ['Dockerfile', 'slim'],
      ['Dockerfile', 'full'],
      ['Dockerfile', 'slim'],
      ['Dockerfile', 'full'],
      ['Dockerfile', 'slim'],
      ['Dockerfile', 'full'],
    ]);
    for (const step of dockerBuilds) {
      expect(step.with['build-args'], step.name).toContain('VERSION=ci');
      expect(step.with['build-args'], step.name).toContain(`SOURCE_COMMIT=${mergeCommit}`);
    }

    // If any docker compose build step is added later, it must still pass
    // fail-closed identity environment variables.
    const composeSteps = stepsOf(pullRequest).filter(
      (step) =>
        typeof step.run === 'string' &&
        step.run.includes('docker compose') &&
        /\bbuild\b/.test(step.run)
    );
    for (const step of composeSteps) {
      expect(step.env?.VERSION, step.name).toBe('ci');
      expect(step.env?.SOURCE_COMMIT, step.name).toBe(mergeCommit);
    }

    // Release images are built from the tagged commit and must carry the exact
    // expected expressions; a truncated or emptied value must not pass.
    const expectedIdentity = {
      '.github/workflows/release.yml': {
        VERSION: '${{ env.RELEASE_TAG }}',
        SOURCE_COMMIT: '${{ github.sha }}',
      },
      '.github/workflows/release-publish-recovery.yml': {
        VERSION: '${{ env.RELEASE_TAG }}',
        SOURCE_COMMIT: '${{ env.RELEASE_SHA }}',
      },
    };
    const identityLines = (args) =>
      String(args ?? '')
        .trim()
        .split('\n')
        .map((line) => line.trim());
    const hasExactIdentity = (args, expected) => {
      const lines = identityLines(args);
      return (
        lines.length === 2 &&
        lines[0] === `VERSION=${expected.VERSION}` &&
        lines[1] === `SOURCE_COMMIT=${expected.SOURCE_COMMIT}`
      );
    };
    for (const [file, expected] of Object.entries(expectedIdentity)) {
      const releaseBuilds = imageBuilds(readYaml(file));
      expect(releaseBuilds.length, file).toBeGreaterThan(0);
      for (const step of releaseBuilds) {
        expect(identityLines(step.with['build-args']), `${file}: ${step.name}`).toEqual([
          `VERSION=${expected.VERSION}`,
          `SOURCE_COMMIT=${expected.SOURCE_COMMIT}`,
        ]);
        expect(hasExactIdentity(step.with['build-args'], expected), `${file}: ${step.name}`).toBe(
          true
        );
      }
      const exact = `VERSION=${expected.VERSION}\nSOURCE_COMMIT=${expected.SOURCE_COMMIT}`;
      expect(hasExactIdentity(exact, expected), file).toBe(true);
      // Mutating or emptying either expression must fail the exact check.
      expect(hasExactIdentity(`VERSION=\nSOURCE_COMMIT=${expected.SOURCE_COMMIT}`, expected), file).toBe(
        false
      );
      expect(hasExactIdentity(`VERSION=${expected.VERSION}\nSOURCE_COMMIT=`, expected), file).toBe(
        false
      );
      expect(hasExactIdentity(`SOURCE_COMMIT=${expected.SOURCE_COMMIT}`, expected), file).toBe(false);
      expect(hasExactIdentity(`VERSION=${expected.VERSION}`, expected), file).toBe(false);
    }

    // Every buildable Compose service forwards both args. The empty
    // SOURCE_COMMIT default keeps local builds fail-closed.
    for (const file of ['docker-compose.yml', 'docker-compose.manager.yml']) {
      const services = readYaml(file).services;
      const buildable = Object.entries(services).filter(([, service]) => service.build);
      expect(buildable.length, file).toBeGreaterThan(0);
      for (const [name, service] of buildable) {
        expect(imageDockerfiles, `${file}: ${name}`).toContain(service.build.dockerfile);
        expect(service.build.args?.VERSION, `${file}: ${name}`).toBe('${VERSION:-dev}');
        expect(service.build.args?.SOURCE_COMMIT, `${file}: ${name}`).toBe('${SOURCE_COMMIT:-}');
      }
    }

    // The local CI scripts derive the same identity from the checkout itself.
    const head = spawnSync('git', ['rev-parse', 'HEAD'], { cwd: repoRoot, encoding: 'utf8' })
      .stdout.trim();
    expect(head).toMatch(/^[0-9a-f]{40}$/);
    const quotedRoot = JSON.stringify(repoRoot);
    for (const script of [
      'runtime12-docker-smoke.sh',
      'runtime14-failure-e2e.sh',
      'runtime17-activation-e2e.sh',
      'runtime18-secret-state-e2e.sh',
      'runtime19-phase1-exit-e2e.sh',
    ]) {
      const lines = readFileSync(path.join(repoRoot, 'bin', 'ci', script), 'utf8').split('\n');
      const lastExport = lines.map((line) => line.startsWith('export SOURCE_COMMIT=')).lastIndexOf(true);
      expect(lastExport, script).toBeGreaterThan(0);
      const header = lines
        .slice(0, lastExport + 1)
        // `bash -c` leaves BASH_SOURCE empty, so pin the worktree root instead.
        .map((line) => (line.startsWith('repo_root=') ? `repo_root=${quotedRoot}` : line))
        .join('\n');
      const result = spawnSync(
        'bash',
        ['-c', `${header}\nprintf '%s\\n%s' "$VERSION" "$SOURCE_COMMIT"`],
        { cwd: repoRoot, encoding: 'utf8', env: { ...process.env, VERSION: '', SOURCE_COMMIT: '' } }
      );
      expect(result.status, `${script}: ${result.stderr}`).toBe(0);
      const [version, commit] = result.stdout.split('\n');
      expect(version, script).toMatch(/^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$/);
      expect(version.toLowerCase(), script).not.toBe('unknown');
      expect(commit, script).toBe(head);
    }
  });

  it('keeps Manager Runtime race, vet, and Windows portability gates', () => {
    const workflow = readWorkflow('pr-check.yml');
    const managerJob = jobBlock(workflow, 'manager-server');
    const windowsJob = jobBlock(workflow, 'manager-server-windows-sqlite');

    expect(managerJob).toContain(
      'go test -race ./internal/service/cpaupdate ./internal/service/runtime ./internal/repository/setting ./internal/service/bootstrap'
    );
    expect(managerJob).toContain("if: needs.changes.outputs.manager_runtime == 'true'");
    expect(managerJob).not.toContain("if: needs.changes.outputs.runtime_lifecycle == 'true'");
    expect(managerJob).toContain('run: go vet ./...');
    expect(windowsJob).toContain(
      'go test ./internal/service/runtime ./internal/repository/setting ./internal/service/bootstrap'
    );
    expect(windowsJob).toContain("needs.changes.outputs.manager_runtime == 'true'");
    expect(windowsJob).not.toContain("needs.changes.outputs.runtime_lifecycle == 'true'");
    expect(windowsJob).toContain('run: go build ./cmd/cpa-manager-plus');
  });

  it('keeps bundle and Windows preflight validation as conditional required gates', () => {
    const workflow = readWorkflow('pr-check.yml');
    const scopeJob = jobBlock(workflow, 'changes');
    const managerCmdJob = jobBlock(workflow, 'manager-server-cmd');
    const bundleJob = jobBlock(workflow, 'manager-bundle-race');
    const windowsJob = jobBlock(workflow, 'manager-server-windows-sqlite');
    const windowsBundleJob = jobBlock(workflow, 'manager-server-windows-bundle');

    for (const output of [
      'windows_preflight',
      'bundle_boundary',
      'manager_runtime',
      'fresh_adoption_cpa',
      'runtime_lifecycle',
      'repo_panel_lite',
      'repo_upgrade_scripts',
      'repo_packaged_preflight',
    ]) {
      expect(scopeJob).toContain(`${output}: \${{ steps.classify.outputs.${output} }}`);
    }

    const managerJob = jobBlock(workflow, 'manager-server');
    expect(managerJob).toContain('all_pkgs="$(go list ./...)"');
    expect(managerJob).toContain('if [ "${#pkgs[@]}" -eq 0 ]; then');
    expect(managerCmdJob).toContain('go test -timeout 20m ./cmd/cpa-manager-plus');

    // The maintenancebundle race gate is sharded; the planner assigns its
    // tests, and the small companion packages stay in a separate invocation so
    // the shard's `-run` filter cannot silence them.
    expect(bundleJob).toContain("needs.changes.outputs.bundle_boundary == 'true'");
    expect(bundleJob).toContain('go test -race -count=1 -timeout 20m -json -run');
    expect(bundleJob).toContain('--pkg ./internal/service/maintenancebundle');
    expect(bundleJob).toContain('--race');
    expect(bundleJob).toContain('--shards 4');
    expect(bundleJob).toContain(
      'go test -race -count=1 -timeout 20m -json ./internal/command/managerdatabundle ./internal/processlock'
    );
    expect(windowsJob).toContain("needs.changes.outputs.windows_preflight == 'true'");
    expect(windowsJob).toContain('./internal/command/cpaexport');
    expect(windowsBundleJob).toContain("needs.changes.outputs.bundle_boundary == 'true'");
    expect(windowsBundleJob).toContain(
      'go test -count=1 -timeout 20m -json ./internal/service/maintenancebundle ./internal/command/managerdatabundle'
    );
  });

  it('shards the Manager Server race gates without dropping coverage', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const freshJob = workflow.jobs['manager-fresh-race'];
    const freshSupportJob = workflow.jobs['manager-fresh-support-race'];
    const bundleJob = workflow.jobs['manager-bundle-race'];

    // Both sharded race gates fan out over the same four shards their planner
    // is told about; a mismatch would leave tests unassigned.
    for (const [jobName, job] of [
      ['manager-fresh-race', freshJob],
      ['manager-bundle-race', bundleJob],
    ]) {
      expect(job, jobName).toBeDefined();
      expect(job.needs, jobName).toEqual('changes');
      expect(job.strategy, jobName).toEqual({
        'fail-fast': false,
        matrix: { shard: [0, 1, 2, 3] },
      });
      const plan = job.steps.find((step) => /plan/i.test(step.name));
      expect(plan.run, jobName).toContain('--shards 4');
      expect(plan.run, jobName).toContain('${{ matrix.shard }}');
      const run = job.steps.find((step) => /json -run/.test(step.run ?? ''));
      expect(run.run, jobName).toContain('bin/ci/go-test-shard.mjs verify');
      expect(job.steps.some((step) => step.if === 'failure()'), jobName).toBe(true);
      expect(
        job.steps.filter((step) => /-json -run/.test(step.run ?? '')).length,
        jobName
      ).toBe(1);
    }

    const expectedFreshIf =
      "needs.changes.outputs.manager_server == 'true' && (needs.changes.outputs.manager_fresh_race == 'true' || github.event_name == 'push')";
    expect(freshJob.if.trim()).toBe(expectedFreshIf);
    expect(bundleJob.if).toBe(
      "needs.changes.outputs.manager_server == 'true' && needs.changes.outputs.bundle_boundary == 'true'"
    );

    // Fresh support packages run in their own parallel job without `-run` so
    // shard 0 is not overloaded and no global `-run` filter can deselect them.
    expect(freshJob.steps.filter((step) => step.if === 'matrix.shard == 0').length).toBe(0);
    expect(freshSupportJob).toBeDefined();
    expect(freshSupportJob.needs).toEqual('changes');
    expect(freshSupportJob.if.trim()).toBe(expectedFreshIf);
    const freshSupportStep = freshSupportJob.steps.find((step) => /go test/.test(step.run ?? ''));
    expect(freshSupportStep).toBeDefined();
    expect(freshSupportStep.run).not.toContain('-run');
    expect(freshSupportStep.run).not.toContain('./cmd/cpa-manager-plus');
    expect(freshSupportStep.run).toContain('./internal/service/freshstrategy');
    expect(freshSupportJob.steps.some((step) => step.if === 'failure()')).toBe(true);

    // Bundle companion packages stay on shard 0 in a separate invocation without `-run`.
    const bundleSupport = bundleJob.steps.filter(
      (step) => step.if === 'matrix.shard == 0' && /go test/.test(step.run ?? '')
    );
    expect(bundleSupport.length).toBe(1);
    expect(bundleSupport[0].run).not.toContain('-run');
    expect(bundleSupport[0].run).not.toContain('./internal/service/maintenancebundle');
  });

  // The aggregate is what branch protection reads, so every job in the file
  // must be one of its needs; adding a gate without wiring it here would let a
  // failure pass the PR.
  it('requires every workflow job in the required-check aggregate', () => {
    const workflow = parseYaml(readWorkflow('pr-check.yml'));
    const requiredNeeds = workflow.jobs.required.needs;
    for (const jobName of Object.keys(workflow.jobs)) {
      if (jobName === 'required') continue;
      expect(requiredNeeds, jobName).toContain(jobName);
    }
  });

  it('fails Required checks when required Runtime validation fails or is cancelled', () => {
    const requiredJob = jobBlock(readWorkflow('pr-check.yml'), 'required');
    const script = requiredJob.split('        run: |\n')[1].replace(/^ {10}/gm, '');
    const successResults = Object.fromEntries(
      [...requiredJob.matchAll(/^\s+([A-Z0-9_]+_RESULT):/gm)].map(([, name]) => [name, 'success'])
    );

    for (const [resultName, checkName] of [
      ['MANAGER_SERVER_CMD_RESULT', 'Manager Server (cmd)'],
      ['RUNTIME_SUPERVISOR_RESULT', 'Runtime Supervisor'],
      ['RUNTIME_SUPERVISOR_WINDOWS_RESULT', 'Runtime Supervisor (Windows)'],
      ['WINDOWS_BUNDLE_RESULT', 'Manager Server Bundle (Windows)'],
      ['ARM64_LINUX_RESULT', 'ARM64 Linux'],
      ['DOCKER_BUILD_RESULT', 'Docker Build'],
      ['MANAGER_FRESH_RACE_RESULT', 'Manager Server Fresh race'],
      ['MANAGER_FRESH_SUPPORT_RACE_RESULT', 'Manager Server Fresh support race'],
      ['MANAGER_BUNDLE_RACE_RESULT', 'Manager Server bundle race'],
    ]) {
      for (const result of ['success', 'skipped', 'failure', 'cancelled']) {
        const execution = spawnSync('bash', ['-c', script], {
          encoding: 'utf8',
          env: { ...process.env, ...successResults, [resultName]: result },
        });
        expect(execution.error).toBeUndefined();
        expect(execution.status).toBe(['success', 'skipped'].includes(result) ? 0 : 1);
        if (['failure', 'cancelled'].includes(result)) {
          expect(execution.stderr).toContain(
            `${checkName} did not complete successfully: ${result}`
          );
        }
      }
    }
  });

  it('keeps the existing main and dev workflow triggers without retired v2 branch', () => {
    for (const workflowName of ['pr-check.yml', 'upgrade-docker.yml']) {
      const workflow = readWorkflow(workflowName);
      const trigger = workflow.slice(0, workflow.indexOf('\npermissions:'));
      for (const event of ['pull_request', 'push']) {
        expect(trigger, `${workflowName}:${event}`).toContain(
          `  ${event}:\n    branches:\n      - main\n      - dev\n`
        );
        expect(trigger, `${workflowName}:${event}`).not.toContain('- v2\n');
      }
    }
    const prTemplate = readWorkflow('pr-template.yml');
    const prTemplateTrigger = prTemplate.slice(0, prTemplate.indexOf('\npermissions:'));
    expect(prTemplateTrigger).toContain('  pull_request:\n    branches:\n      - main\n      - dev\n');
    expect(prTemplateTrigger).not.toContain('- v2\n');
  });

  it('keeps release content validation inside the stable required-check aggregate', () => {
    const workflow = readWorkflow('pr-check.yml');
    const releaseJob = jobBlock(workflow, 'release-content');
    const requiredJob = jobBlock(workflow, 'required');

    expect(releaseJob).toContain('name: Release Content');
    expect(releaseJob).toContain('--changed-content --null');
    expect(releaseJob).toContain('--dry-run --allow-v2-beta');
    expect(releaseJob).toContain('--diff-filter=A -z');
    expect(requiredJob).toContain('- release-content');
    expect(requiredJob).toContain("RELEASE_CONTENT_RESULT: ${{ needs['release-content'].result }}");
    expect(requiredJob).toContain('"Release Content:${RELEASE_CONTENT_RESULT}"');
  });

  it('runs migration tests in Native Control and gates ARM64 Linux verification in pr-check.yml', () => {
    const raw = readWorkflow('pr-check.yml');
    const workflow = parseYaml(raw);
    const changesJob = workflow.jobs.changes;
    expect(changesJob.outputs.arm64_linux).toBe('${{ steps.classify.outputs.arm64_linux }}');

    const nativeControl = jobBlock(raw, 'native-control');
    expect(nativeControl).toContain('node --test bin/native/native-launcher.test.mjs bin/native/migrate-from-v1.test.mjs');

    const arm64Job = workflow.jobs['arm64-linux'];
    expect(arm64Job).toBeDefined();
    expect(arm64Job['runs-on']).toBe('ubuntu-24.04-arm');
    expect(arm64Job.needs).toBe('changes');
    expect(arm64Job.if).toBe("needs.changes.outputs.arm64_linux == 'true'");
    const arm64Block = jobBlock(raw, 'arm64-linux');
    expect(arm64Block).toContain('go test -count=1 ./internal/service/updatecheck ./internal/service/upgradeworker');
    expect(arm64Block).toContain('go test -count=1 ./cmd/cpamp-launcher ./internal/update');
    expect(arm64Block).toContain("go test -count=1 -run '^TestAcquireArtifact' ./internal/lifecycle");
    expect(arm64Block).toContain('node --test bin/native/migrate-from-v1.test.mjs');
    expect(arm64Block).toContain('bash -n');

    const requiredJob = jobBlock(raw, 'required');
    expect(requiredJob).toContain('- arm64-linux');
    expect(requiredJob).toContain("ARM64_LINUX_RESULT: ${{ needs['arm64-linux'].result }}");
    expect(requiredJob).toContain('"ARM64 Linux:${ARM64_LINUX_RESULT}"');
  });

  it('prevents metadata-action from moving the mutable latest tag', () => {
    for (const workflowName of ['release.yml', 'release-publish-recovery.yml']) {
      const workflow = readWorkflow(workflowName);
      expect(workflow).toContain('flavor: |\n            latest=false');
    }
  });

  it('runs repository-level release and installer tests from the root test entry', () => {
    const packageJson = JSON.parse(readFileSync(path.join(repoRoot, 'package.json'), 'utf8'));
    expect(packageJson.scripts.test).toContain('test:web');
    expect(packageJson.scripts.test).toContain('test:repo');
    expect(packageJson.scripts['test:repo']).toBe(
      'vitest run tests/*.test.mjs --exclude tests/nativeControlScripts.test.mjs'
    );
  });

  it('runs the Upgrade harness unit tests on every run, without Docker', () => {
    const workflow = readWorkflow('upgrade-docker.yml');
    const job = jobBlock(workflow, 'upgrade-docker');
    const nodeStep = stepBlock(job, 'Set up Node');
    const testStep = stepBlock(job, 'Test the Upgrade harness without Docker');

    expect(testStep).toContain('run: node --test bin/ci/upgrade-docker.test.mjs');
    expect(testStep).not.toMatch(/^\s+if:/m);
    expect(testStep).not.toContain('continue-on-error');
    expect(nodeStep).not.toMatch(/^\s+if:/m);
    expect(job.indexOf('- name: Set up Node')).toBeLessThan(
      job.indexOf('- name: Test the Upgrade harness without Docker')
    );
    expect(job.indexOf('- name: Test the Upgrade harness without Docker')).toBeLessThan(
      job.indexOf('- name: Classify the skip variable')
    );
  });

  it('runs the Panel Lite harness suite in the Repo Contracts job when relevant paths change or on push', async () => {
    const repoJob = jobBlock(readWorkflow('pr-check.yml'), 'repo-contracts');
    const testStep = stepBlock(repoJob, 'Test Panel Lite acceptance harness');

    expect(testStep).toContain('run: node --test bin/ci/panel-lite-cpa-v8.test.mjs');
    expect(testStep).toContain(
      "if: needs.changes.outputs.repo_panel_lite == 'true' || github.event_name == 'push'"
    );
    expect(testStep).not.toContain('continue-on-error');
    const parsed = parseYaml(readWorkflow('pr-check.yml'));
    const repoJobIf = parsed.jobs['repo-contracts'].if.trim().replace(/\s+/g, ' ');
    expect(repoJobIf).toBe(
      "needs.changes.outputs.repo_contracts == 'true' || (github.event_name == 'push' && ( github.ref == 'refs/heads/main' || needs.changes.outputs.docs_only != 'true' ))"
    );
    expect(parsed.jobs.changes.outputs.docs_only).toBe('${{ steps.classify.outputs.docs_only }}');

    // Evaluate the exact `repo-contracts` condition across PR and branch-push
    // scenarios using the live classifier so non-doc `dev` pushes never slip
    // through while docs-only `dev` pushes skip the 9-minute repo suite.
    const { classifyChangedFiles } = await import('../bin/ci/classify-pr-checks.mjs');
    const evalRepoContractsIf = (files, eventName, ref) => {
      const raw = classifyChangedFiles(files);
      const outputs = Object.fromEntries(
        Object.entries(raw).map(([key, value]) => [key, String(value)])
      );
      const expr = repoJobIf
        .replace(/needs\.changes\.outputs\.([a-z0-9_]+)/g, (_, key) => JSON.stringify(outputs[key] ?? ''))
        .replace(/github\.event_name/g, JSON.stringify(eventName))
        .replace(/github\.ref/g, JSON.stringify(ref));
      return Boolean(new Function(`return (${expr});`)());
    };

    expect(evalRepoContractsIf(['docs/releases/v2.0.5.md'], 'pull_request', 'refs/heads/dev')).toBe(false);
    expect(evalRepoContractsIf(['docs/releases/v2.0.5.md'], 'push', 'refs/heads/dev')).toBe(false);
    expect(evalRepoContractsIf(['README.md'], 'push', 'refs/heads/dev')).toBe(false);
    expect(
      evalRepoContractsIf(
        ['docs/architecture/evidence/v2-beta-readiness/gate-bc-readiness-report.md'],
        'push',
        'refs/heads/dev'
      )
    ).toBe(true);
    expect(evalRepoContractsIf(['bin/ci/fresh-new-installation.mjs'], 'push', 'refs/heads/dev')).toBe(true);
    expect(
      evalRepoContractsIf(['bin/ci/fresh-new-installation.mjs', 'docs/releases/v2.0.5.md'], 'push', 'refs/heads/dev')
    ).toBe(true);
    expect(evalRepoContractsIf(['.gitattributes'], 'push', 'refs/heads/dev')).toBe(true);
    expect(evalRepoContractsIf(['docs/releases/v2.0.5.md'], 'push', 'refs/heads/main')).toBe(true);
    expect(evalRepoContractsIf([], 'push', 'refs/heads/dev')).toBe(true);
    const gatedSteps = new Map(
      parsed.jobs['repo-contracts'].steps.map((step) => [step.name, step.if])
    );
    expect(gatedSteps.get('Test Panel Lite acceptance harness')).toBe(
      "needs.changes.outputs.repo_panel_lite == 'true' || github.event_name == 'push'"
    );
    expect(gatedSteps.get('Test Docker upgrade orchestration')).toBe(
      "needs.changes.outputs.repo_upgrade_scripts == 'true' || github.event_name == 'push'"
    );
    expect(gatedSteps.get('Verify packaged read-only preflight HTTP transport')).toBe(
      "needs.changes.outputs.repo_packaged_preflight == 'true' || github.event_name == 'push'"
    );
    expect(repoJob.indexOf('- name: Test D harness lifecycle')).toBeLessThan(
      repoJob.indexOf('- name: Test Panel Lite acceptance harness')
    );
  });

  it('runs the Docker upgrade orchestration and harness suites in the Repo Contracts PR check job when upgrade paths change or on push', () => {
    const repoJob = jobBlock(readWorkflow('pr-check.yml'), 'repo-contracts');
    const orchestrationStep = stepBlock(repoJob, 'Test Docker upgrade orchestration');
    const harnessStep = stepBlock(repoJob, 'Test Upgrade Docker acceptance harness');

    expect(orchestrationStep).toContain('bash -n bin/upgrade-cpamp-v2.sh');
    expect(orchestrationStep).toContain('node --test bin/upgrade/upgrade-cpamp-v2.test.mjs');
    expect(orchestrationStep).toContain(
      "if: needs.changes.outputs.repo_upgrade_scripts == 'true' || github.event_name == 'push'"
    );
    expect(orchestrationStep).not.toContain('continue-on-error');

    expect(harnessStep).toContain('run: node --test bin/ci/upgrade-docker.test.mjs');
    expect(harnessStep).toContain(
      "if: needs.changes.outputs.repo_upgrade_scripts == 'true' || github.event_name == 'push'"
    );
    expect(harnessStep).not.toContain('continue-on-error');

    expect(repoJob.indexOf('- name: Test Gate B/C readiness harness')).toBeLessThan(
      repoJob.indexOf('- name: Test Docker upgrade orchestration')
    );
    expect(repoJob.indexOf('- name: Test Docker upgrade orchestration')).toBeLessThan(
      repoJob.indexOf('- name: Test Upgrade Docker acceptance harness')
    );
    expect(repoJob.indexOf('- name: Test Upgrade Docker acceptance harness')).toBeLessThan(
      repoJob.indexOf('- name: Build packaged web bundle')
    );
  });

  it('uses NUL-delimited Git paths before classification and release validation', () => {
    const workflow = readWorkflow('pr-check.yml');

    expect(workflow).toContain('git diff --name-only --no-renames -z');
    expect(workflow).toContain('git show --pretty=format: --name-only --no-renames -z');
    expect(workflow).toContain('classify-pr-checks.mjs --null');
  });

  it('serializes every publishing stage behind release preflight', () => {
    const workflow = parseYaml(readWorkflow('release.yml'));
    for (const jobName of [
      'build_release_assets',
      'inspect_github_release',
      'build_and_push_docker',
      'update_dockerhub_overview',
      'package_release_assets',
      'publish_github_release',
      'publish_update_index',
      'reconcile_v2_beta_aliases',
      'notify_telegram',
    ]) {
      const needs = workflow.jobs[jobName]?.needs;
      const list = Array.isArray(needs) ? needs : needs ? [needs] : [];
      expect(list, `${jobName} must depend on preflight`).toContain('preflight');
    }
  });

  it('exposes a serialized dry-run path and rejects legacy release-note fallback', () => {
    const workflow = readWorkflow('release.yml');

    expect(workflow).toContain('workflow_dispatch:');
    expect(workflow).toContain('version:');
    expect(workflow).toContain('dry_run=true');
    expect(workflow).toContain(
      "import { parseReleaseTag } from './bin/release/validate-release.mjs'"
    );
    expect(workflow).toContain('group: release-publish');
    expect(workflow).toContain('cancel-in-progress: false');
    expect(workflow).not.toContain('Generate release notes');
    expect(workflow).not.toContain('git log --pretty');
    expect(workflow).not.toContain('previous_tag');
  });

  it.each([
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0-beta.1', 'true', true],
    ['workflow_dispatch', 'refs/heads/v2', 'v2.0.0-beta.1', 'true', true],
    ['workflow_dispatch', 'refs/heads/dev', 'v2.0.0-beta.1', 'true', false],
    ['workflow_dispatch', 'refs/heads/v2', 'v1.14.11', 'true', false],
    ['workflow_dispatch', 'refs/heads/main', 'v1.14.11', 'true', true],
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0-beta.1', 'false', false],
    ['workflow_dispatch', 'refs/heads/v2', 'v2.0.0-beta.1', 'false', false],
    ['push', 'refs/tags/v2.0.0-beta.1', 'v2.0.0-beta.1', '', true],
    ['push', 'refs/tags/v2.0.0', 'v2.0.0', '', true],
    ['push', 'refs/tags/v2.0.0-rc.1', 'v2.0.0-rc.1', '', true],
    ['push', 'refs/tags/v2.0.0-alpha.1', 'v2.0.0-alpha.1', '', false],
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0', 'false', false],
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0-rc.1', 'false', false],
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0-rc.1', 'true', true],
    ['workflow_dispatch', 'refs/heads/main', 'v2.0.0', 'true', true],
    ['workflow_dispatch', 'refs/heads/v2', 'v2.0.0', 'true', false],
    ['workflow_dispatch', 'refs/heads/v2', 'v2.0.0-rc.1', 'true', false],
    ['workflow_dispatch', 'refs/heads/dev', 'v2.0.0', 'true', false],
    ['workflow_dispatch', 'refs/heads/dev', 'v2.0.0-rc.1', 'true', false],
  ])('enforces release context gates: %s %s %s dry=%s', (event, ref, tag, dryRun, accepted) => {
    const workflow = parseYaml(readWorkflow('release.yml'));
    const script = workflow.jobs.preflight.steps.find((step) => step.id === 'context').run;
    const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-release-context-'));
    try {
      const result = spawnSync('bash', ['-c', script], {
        cwd: repoRoot, encoding: 'utf8', env: { ...process.env,
          EVENT_NAME: event, EVENT_REF: ref, EVENT_REF_NAME: tag,
          INPUT_VERSION: tag, INPUT_DRY_RUN: dryRun, GITHUB_OUTPUT: path.join(scratch, 'output'),
        },
      });
      expect(result.status === 0, result.stderr).toBe(accepted);
      const isAlpha = tag.includes('-alpha.');
      const isRcOrStable = tag === 'v2.0.0-rc.1' || tag === 'v2.0.0';
      if (isAlpha) {
        expect(result.stderr).toContain('Expected a canonical v2 release tag');
      } else if (tag.startsWith('v2.') && event === 'workflow_dispatch' && dryRun === 'false') {
        expect(result.stderr).toContain(
          'v2 workflow_dispatch only allows dry_run=true; real v2 publishes require pushing a protected v2.x.y-beta.N, v2.x.y-rc.N, or v2.x.y tag'
        );
      } else if (isRcOrStable && !accepted) {
        expect(result.stderr).toContain('Release dispatch requires main');
      }
      if (accepted && tag.startsWith('v2.')) {
        const output = readFileSync(path.join(scratch, 'output'), 'utf8');
        const expectedChannel = tag.includes('-beta.') ? 'beta' : tag.includes('-rc.') ? 'rc' : 'stable';
        const expectedPrerelease = expectedChannel === 'stable' ? 'false' : 'true';
        expect(output).toContain('release_major=2');
        expect(output).toContain(`version_tag=${tag.slice(1)}`);
        expect(output).toContain(`prerelease=${expectedPrerelease}`);
        expect(output).toContain(`channel=${expectedChannel}`);
        expect(output).toContain(`dry_run=${event === 'push' ? 'false' : 'true'}`);
      }
    } finally { rmSync(scratch, { recursive: true, force: true }); }
  });

  it.each([
    { major: '2', channel: 'beta', remoteHasV2: true, expectExit: 0, expectV2Fetched: true },
    { major: '2', channel: 'beta', remoteHasV2: false, expectExit: 2, expectV2Fetched: true },
    { major: '2', channel: 'rc', remoteHasV2: true, expectExit: 0, expectV2Fetched: false },
    { major: '2', channel: 'rc', remoteHasV2: false, expectExit: 0, expectV2Fetched: false },
    { major: '2', channel: 'stable', remoteHasV2: true, expectExit: 0, expectV2Fetched: false },
    { major: '2', channel: 'stable', remoteHasV2: false, expectExit: 0, expectV2Fetched: false },
    { major: '1', channel: 'stable', remoteHasV2: false, expectExit: 0, expectV2Fetched: false },
  ])(
    'guards release.yml origin/v2 fetch: major=$major channel=$channel remoteHasV2=$remoteHasV2',
    ({ major, channel, remoteHasV2, expectExit, expectV2Fetched }) => {
      const workflow = parseYaml(readWorkflow('release.yml'));
      const step = workflow.jobs.preflight.steps.find(
        (candidate) => candidate.name === 'Fetch protected branch refs'
      );
      expect(step).toBeDefined();
      expect(step.env).toEqual({
        RELEASE_MAJOR: '${{ steps.context.outputs.release_major }}',
        RELEASE_CHANNEL: '${{ steps.context.outputs.channel }}',
      });

      const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-fetch-refs-'));
      const logFile = path.join(scratch, 'git.log');
      writeFileSync(
        path.join(scratch, 'git'),
        [
          '#!/bin/sh',
          'set -eu',
          'printf "%s\\n" "$*" >> "$GIT_LOG"',
          'if [ "$1" = "fetch" ]; then',
          '  for arg in "$@"; do',
          '    if [ "$arg" = "+refs/heads/v2:refs/remotes/origin/v2" ] && [ "$REMOTE_HAS_V2" != "true" ]; then',
          '      echo "fatal: couldn\'t find remote ref refs/heads/v2" >&2',
          '      exit 2',
          '    fi',
          '  done',
          '  exit 0',
          'fi',
          'exit 1',
          '',
        ].join('\n'),
        { mode: 0o755 }
      );

      try {
        const result = spawnSync('bash', ['-c', step.run], {
          cwd: repoRoot,
          encoding: 'utf8',
          env: {
            ...process.env,
            PATH: `${scratch}:${process.env.PATH}`,
            GIT_LOG: logFile,
            REMOTE_HAS_V2: String(remoteHasV2),
            RELEASE_MAJOR: major,
            RELEASE_CHANNEL: channel,
          },
        });
        expect(result.error).toBeUndefined();
        expect(result.status, result.stderr).toBe(expectExit);
        const gitCalls = readFileSync(logFile, 'utf8').trim().split('\n');
        expect(gitCalls.some((line) => line.startsWith('ls-remote '))).toBe(false);
        const fetchCall = gitCalls.find((line) => line.startsWith('fetch '));
        expect(fetchCall).toContain('+refs/heads/main:refs/remotes/origin/main');
        expect(fetchCall).toContain('+refs/heads/dev:refs/remotes/origin/dev');
        if (expectV2Fetched) {
          expect(fetchCall).toContain('+refs/heads/v2:refs/remotes/origin/v2');
        } else {
          expect(fetchCall).not.toContain('refs/heads/v2');
        }
      } finally {
        rmSync(scratch, { recursive: true, force: true });
      }
    }
  );

  it('keeps v2 Beta candidate build push-free, publishes immutable tags safely, reconciles aliases post-publication, and guards 1.x latest', () => {
    const rawWorkflow = readWorkflow('release.yml');
    const workflow = parseYaml(rawWorkflow);
    const jobs = workflow.jobs;
    const ociScript = readFileSync(
      path.join(repoRoot, 'bin', 'release', 'publish-v2-oci-tags.sh'),
      'utf8'
    );
    const build = jobBlock(rawWorkflow, 'build_release_assets');
    expect(build).toContain("PACKAGE_MODE: ${{ needs.preflight.outputs.release_major == '2' && 'v2' || 'v1' }}");
    expect(build).toContain('for arch in amd64 arm64; do');
    expect(build).toContain('cpamp-native-v2_${RELEASE_TAG}_linux_${arch}.tar.gz');
    expect(build).toContain('cpamp-slot_${RELEASE_TAG}_linux_${arch}.tar.gz');
    expect(build).toContain('--platform "linux/${arch}"');
    expect(build).toContain('slot_stage="${RUNNER_TEMP}/slot_stage_${arch}"');
    expect(build).toContain('extractSlotMetadataFromArchive');
    expect(build).toContain('CPAMP_SLOT_SIGNING_PRIVATE_KEY secret is required to package ${RELEASE_TAG} slot archive.');

    const docker = jobs.build_and_push_docker.steps;
    expect(jobs.build_and_push_docker.env.REGISTRY_OPERATION).toBe(
      "${{ needs.inspect_github_release.outputs.state == 'artifact' && 'reuse' || 'publish' }}"
    );
    const qemuStep = docker.find((step) => step.name === 'Set up QEMU');
    expect(qemuStep.if).toBe("env.RELEASE_MAJOR == '1' || env.DRY_RUN == 'true' || needs.inspect_github_release.outputs.state != 'artifact'");
    expect(docker.find((step) => step.name === 'Build and publish Manager Server image').if).toBe("env.RELEASE_MAJOR == '1'");
    const rerunGuardIndex = docker.findIndex(
      (step) => step.name === 'Guard against unsafe v2 Beta candidate rebuild on rerun'
    );
    const candidateIndex = docker.findIndex(
      (step) => step.name === 'Build and verify Embedded OCI candidate without publication'
    );
    expect(rerunGuardIndex).toBeGreaterThan(-1);
    expect(candidateIndex).toBeGreaterThan(rerunGuardIndex);
    const rerunGuard = docker[rerunGuardIndex];
    expect(rerunGuard.if).toBe(
      "env.RELEASE_MAJOR == '2' && env.DRY_RUN != 'true' && github.run_attempt > 1 && needs.inspect_github_release.outputs.state != 'artifact'"
    );
    expect(rerunGuard.run).toContain('REGISTRY_OPERATION=probe-absent bash bin/release/publish-v2-oci-tags.sh');
    expect(rerunGuard.run).toContain('release-publish-recovery.yml');
    expect(rerunGuard.run).toContain('failed_run_id=');
    expect(rerunGuard.run).toContain('failed_run_attempt=');

    const candidate = docker[candidateIndex];
    expect(candidate.if).toBe("env.RELEASE_MAJOR == '2' && (env.DRY_RUN == 'true' || needs.inspect_github_release.outputs.state != 'artifact')");
    for (const script of ['build-embedded-candidate.sh --version "${VERSION_TAG}"', 'verify-embedded-candidate.py', 'render-embedded-compose.mjs'])
      expect(candidate.run).toContain(script);
    expect(candidate.env.CPAMP_CANDIDATE_LOAD).toBe('0');
    expect(candidate.run).not.toMatch(/--push|docker push|skopeo/);
    const evidenceUploadIndex = docker.findIndex(
      (step) => step.name === 'Upload Embedded candidate evidence'
    );
    const slimOciUploadIndex = docker.findIndex(
      (step) => step.name === 'Upload verified slim OCI archive for recovery'
    );
    const fullOciUploadIndex = docker.findIndex(
      (step) => step.name === 'Upload verified full OCI archive for recovery'
    );
    const immutablePushIndex = docker.findIndex(
      (step) => step.name === 'Publish or reuse immutable v2 Beta image tags'
    );
    const reusedUploadIndex = docker.findIndex(
      (step) => step.name === 'Upload reused Embedded release pairing'
    );
    expect(evidenceUploadIndex).toBeGreaterThan(candidateIndex);
    expect(slimOciUploadIndex).toBeGreaterThan(evidenceUploadIndex);
    expect(fullOciUploadIndex).toBeGreaterThan(slimOciUploadIndex);
    expect(immutablePushIndex).toBeGreaterThan(fullOciUploadIndex);
    expect(docker[evidenceUploadIndex].with.name).toBe(
      'embedded-candidate-${{ needs.preflight.outputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(docker[evidenceUploadIndex].with.overwrite).toBe(false);
    expect(docker[slimOciUploadIndex].with.name).toBe(
      'embedded-oci-slim-${{ needs.preflight.outputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(docker[slimOciUploadIndex].with.path).toBe(
      '${{ runner.temp }}/v2-embedded-candidate/slim.oci.tar'
    );
    expect(docker[slimOciUploadIndex].with.overwrite).toBe(false);
    expect(docker[fullOciUploadIndex].with.name).toBe(
      'embedded-oci-full-${{ needs.preflight.outputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(docker[fullOciUploadIndex].with.path).toBe(
      '${{ runner.temp }}/v2-embedded-candidate/full.oci.tar'
    );
    expect(docker[fullOciUploadIndex].with.overwrite).toBe(false);
    expect(docker[reusedUploadIndex].with.name).toBe(
      'embedded-candidate-${{ needs.preflight.outputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(docker[reusedUploadIndex].with.overwrite).toBe(false);

    // Every upload-artifact step in release.yml MUST enforce overwrite: false so reruns never destroy earlier attempts.
    for (const [jobName, jobDef] of Object.entries(jobs)) {
      for (const step of jobDef.steps ?? []) {
        if (typeof step.uses === 'string' && step.uses.startsWith('actions/upload-artifact@')) {
          expect(step.with.overwrite, `${jobName}:${step.name}`).toBe(false);
        }
      }
    }
    expect(jobs.build_release_assets.outputs.release_assets_artifact_name).toContain(
      'steps.prepare_release_artifact.outputs.release_assets_artifact_name'
    );
    expect(jobs.build_and_push_docker.outputs.embedded_candidate_artifact_name).toContain(
      'steps.docker_targets.outputs.embedded_candidate_artifact_name'
    );
    expect(jobs.package_release_assets.outputs.release_bundle_artifact_name).toContain(
      'steps.v2_release_state.outputs.release_bundle_artifact_name'
    );
    const immutablePush = docker[immutablePushIndex];
    expect(immutablePush.if).toBe("env.RELEASE_MAJOR == '2' && env.DRY_RUN != 'true'");
    expect(immutablePush.run).toContain('bash bin/release/publish-v2-oci-tags.sh');
    expect(ociScript).toContain('--preserve-digests');
    expect(ociScript).toContain('ghcr.io/cpamp-hq/cpamp');
    expect(ociScript).toContain('docker.io/seakee/cpamp');
    expect(ociScript).toContain('docker.io/seakee/cpa-manager-plus');
    expect(ociScript).toContain('contents/update-index-v2.json?ref=update-channel');
    expect(ociScript).toContain('STOP: immutable tag ${dest} has ${actual}, expected ${digests[i]}');
    expect(ociScript).toContain('if [ "${post_latest_digest}" != "${pre_latest_digest}" ]; then');

    // DockerHub overview update is a non-blocking leaf job that never strands release publication
    // and never routes secret-tainted dockerhub_image through build_and_push_docker outputs.
    expect(docker.find((step) => step.name === 'Update DockerHub overview')).toBeUndefined();
    expect(jobs.build_and_push_docker.outputs?.dockerhub_image).toBeUndefined();
    expect(jobs.build_and_push_docker.outputs?.dockerhub_enabled).toBe(
      '${{ steps.docker_targets.outputs.dockerhub_enabled }}'
    );
    const dockerTargetsStep = docker.find((step) => step.id === 'docker_targets');
    expect(dockerTargetsStep.run).not.toContain('echo "dockerhub_image=');
    const overviewJob = jobs.update_dockerhub_overview;
    expect(overviewJob.needs).toEqual(['preflight', 'build_and_push_docker', 'promote_v2_github_latest']);
    expect(overviewJob.if).toBe("${{ !cancelled() && needs.preflight.result == 'success' && needs.preflight.outputs.dry_run != 'true' && needs.build_and_push_docker.result == 'success' && needs.build_and_push_docker.outputs.dockerhub_enabled == 'true' && (needs.preflight.outputs.release_major != '2' || needs.preflight.outputs.channel != 'stable' || needs.promote_v2_github_latest.result == 'success') }}");
    const overviewStep = overviewJob.steps.find((step) => step.name === 'Update DockerHub overview');
    expect(overviewStep['continue-on-error']).toBe(true);
    expect(overviewStep.with.repository).toBe(
      "${{ secrets.DOCKERHUB_USERNAME }}/${{ needs.preflight.outputs.release_major == '2' && 'cpamp' || 'cpa-manager-plus' }}"
    );
    for (const downstream of [
      'package_release_assets',
      'publish_github_release',
      'publish_update_index',
      'reconcile_v2_beta_aliases',
      'reconcile_v2_stable_aliases',
      'promote_v2_github_latest',
      'notify_telegram',
    ]) {
      const needs = jobs[downstream].needs ?? [];
      expect(Array.isArray(needs) ? needs : [needs]).not.toContain('update_dockerhub_overview');
    }

    expect(jobs.package_release_assets.if).toBe("needs.preflight.outputs.release_major == '2'");
    const pack = jobBlock(rawWorkflow, 'package_release_assets');
    expect(pack).toContain('--mode assets');
    expect(pack).toContain('--dry-run --allow-v2-beta');
    expect(pack).toContain('--dry-run --allow-v2-beta-dry-run');
    expect(pack).toContain('mv "dist/release/native/cpamp-native-v2_${RELEASE_TAG}_${os}_${arch}.${ext}" dist/release/');
    expect(pack).toContain('"cpamp-native-v2_${RELEASE_TAG}_darwin_arm64.tar.gz"');
    expect(pack).toContain('"cpamp-native-v2_${RELEASE_TAG}_windows_amd64.zip"');
    expect(pack).toContain('--native-archive "${native_archive}"');
    expect(pack).toContain('--slot-archive "${slot_archive}"');
    expect(pack).toContain('"cpamp-native-v2_${RELEASE_TAG}_linux_arm64.tar.gz"');
    expect(pack).toContain('"cpamp-slot_${RELEASE_TAG}_linux_arm64.tar.gz"');
    expect(pack).toContain('test -s "${RUNNER_TEMP}/v2-asset-verification.json"');
    expect(pack).toContain('test -s "${RUNNER_TEMP}/versions.json"');
    expect(pack).toContain('Create or update v2 draft GitHub Release');
    expect(pack).toContain("prerelease: ${{ needs.preflight.outputs.prerelease == 'true' }}");
    expect(pack).toContain('make_latest: false');
    expect(pack).toContain('--mode draft');

    expect(jobs.publish_github_release.if).toContain("needs.preflight.outputs.dry_run != 'true'");
    expect(jobs.publish_github_release.if).toContain('!cancelled()');
    const publishJob = jobBlock(rawWorkflow, 'publish_github_release');
    expect(publishJob).toContain('make_latest: "false"');
    expect(publishJob).toContain('--expected-make-latest false');
    expect(jobs.publish_update_index.with.allow_v2_beta).toBe("${{ needs.preflight.outputs.release_major == '2' }}");
    expect(jobs.publish_update_index.with.v2_channel).toBe("${{ needs.preflight.outputs.release_major == '2' && needs.preflight.outputs.channel || '' }}");
    expect(jobs.reconcile_v2_beta_aliases.needs).toEqual(['preflight', 'publish_github_release', 'publish_update_index']);
    expect(jobs.reconcile_v2_beta_aliases.if).toBe("needs.preflight.outputs.release_major == '2' && needs.preflight.outputs.channel == 'beta' && needs.preflight.outputs.dry_run != 'true'");
    expect(jobs.reconcile_v2_beta_aliases.env.REGISTRY_OPERATION).toBe('aliases');
    // GA-02: v2 Stable runs OCI stable alias reconciliation after update-index,
    // then promotes GitHub Latest (Phase 2) only after both index and aliases succeed.
    expect(jobs.reconcile_v2_stable_aliases.needs).toEqual([
      'preflight',
      'publish_github_release',
      'publish_update_index',
    ]);
    expect(jobs.reconcile_v2_stable_aliases.if).toBe(
      "needs.preflight.outputs.release_major == '2' && needs.preflight.outputs.channel == 'stable' && needs.preflight.outputs.dry_run != 'true'"
    );
    expect(jobs.reconcile_v2_stable_aliases.env.REGISTRY_OPERATION).toBe('stable-aliases');
    expect(jobBlock(rawWorkflow, 'reconcile_v2_stable_aliases')).toContain(
      'publish-v2-oci-tags.sh --reconcile-stable-aliases'
    );
    expect(jobs.promote_v2_github_latest.needs).toEqual([
      'preflight',
      'publish_github_release',
      'publish_update_index',
      'reconcile_v2_stable_aliases',
    ]);
    expect(jobs.promote_v2_github_latest.if).toContain("needs.preflight.outputs.channel == 'stable'");
    expect(jobs.promote_v2_github_latest.if).toContain("needs.publish_update_index.result == 'success'");
    expect(jobs.promote_v2_github_latest.if).toContain("needs.reconcile_v2_stable_aliases.result == 'success'");
    const promoteJob = jobBlock(rawWorkflow, 'promote_v2_github_latest');
    expect(promoteJob).toContain('{"make_latest":"true"}');
    expect(promoteJob).toContain('--expected-make-latest true');
    expect(promoteJob).toContain('--latest-release-json');
    expect(jobs.notify_telegram.needs).toEqual([
      'preflight',
      'publish_github_release',
      'publish_update_index',
      'reconcile_v2_beta_aliases',
      'reconcile_v2_stable_aliases',
      'promote_v2_github_latest',
    ]);
    expect(jobs.notify_telegram.if).toContain("needs.preflight.outputs.dry_run != 'true'");
    expect(jobs.notify_telegram.if).toContain("needs.reconcile_v2_beta_aliases.result == 'success'");
    // GA-02: live RC notifies Telegram without aliases; live Stable gates on both stable aliases and Phase-2 GitHub Latest promotion.
    expect(jobs.notify_telegram.if).toContain("needs.preflight.outputs.release_major == '2' && needs.preflight.outputs.channel == 'rc'");
    expect(jobs.notify_telegram.if).toContain("needs.preflight.outputs.channel == 'beta' && needs.reconcile_v2_beta_aliases.result == 'success'");
    expect(jobs.notify_telegram.if).toContain("needs.preflight.outputs.channel == 'stable' && needs.reconcile_v2_stable_aliases.result == 'success' && needs.promote_v2_github_latest.result == 'success'");
    for (const step of jobs.inspect_github_release.steps.filter((step) => step.uses?.startsWith('softprops/')))
      expect(step.if).toContain("env.DRY_RUN != 'true'");
    for (const step of jobs.package_release_assets.steps.filter((step) => step.uses?.startsWith('softprops/')))
      expect(step.if).toContain("env.DRY_RUN != 'true'");

    // Walk every dependency, rejecting a cycle before it can strand artifacts.
    const visit = (name, ancestors = []) => {
      expect(ancestors, name).not.toContain(name);
      const needs = jobs[name].needs ?? [];
      for (const dependency of typeof needs === 'string' ? [needs] : needs) visit(dependency, [...ancestors, name]);
    };
    for (const name of Object.keys(jobs)) visit(name);
  });

  it('parses every Bash step across release workflows with bash -n and forbids GitHub-unsupported YAML anchors', () => {
    for (const name of ['release.yml', 'update-index-publish.yml', 'update-index-recovery.yml', 'release-publish-recovery.yml', 'release-telegram-recovery.yml']) {
      const raw = readWorkflow(name);
      for (const [index, line] of raw.split('\n').entries()) {
        expect(
          /:\s+[&*][A-Za-z_][A-Za-z0-9_-]*(\s|$)/.test(line),
          `${name}:${index + 1} must not use YAML anchor/alias syntax: ${line}`
        ).toBe(false);
      }
      const doc = parseYaml(raw);
      let checked = 0;
      for (const [jobName, job] of Object.entries(doc.jobs ?? {})) {
        for (const step of job.steps ?? []) {
          if (typeof step.run !== 'string') continue;
          if (step.shell && step.shell !== 'bash') continue;
          checked += 1;
          const check = spawnSync('bash', ['-n'], { input: step.run, encoding: 'utf8' });
          expect(check.status, `${name} :: ${jobName} :: ${step.name}: ${check.stderr}`).toBe(0);
        }
      }
      expect(checked).toBeGreaterThan(0);
    }
    for (const script of ['build-embedded-candidate.sh', 'package-native.sh', 'publish-v2-oci-tags.sh']) {
      const check = spawnSync('bash', ['-n', path.join(repoRoot, 'bin', 'release', script)], {
        encoding: 'utf8',
      });
      expect(check.status, `${script}: ${check.stderr}`).toBe(0);
    }
  });

  it('keeps update-index-publish.yml strictly workflow_call-only, exposes selected beta/stable outputs, and avoids nested concurrency locks', () => {
    const workflow = parseYaml(readWorkflow('update-index-publish.yml'));
    expect(workflow.on.workflow_dispatch).toBeUndefined();
    expect(workflow.concurrency).toBeUndefined();
    expect(workflow.on.workflow_call.inputs.dry_run.default).toBe(false);
    expect(workflow.on.workflow_call.inputs.allow_v2_beta).toMatchObject({ type: 'boolean', default: false });
    expect(workflow.on.workflow_call.inputs.v2_channel).toMatchObject({ type: 'string', default: '' });
    expect(workflow.on.workflow_call.inputs.allow_v2_channel_dry_run).toMatchObject({ type: 'boolean', default: false });
    expect(workflow.on.workflow_call.inputs.withdraw_release).toMatchObject({ type: 'string', default: '' });
    expect(workflow.on.workflow_call.inputs.restore_release).toMatchObject({ type: 'string', default: '' });
    expect(workflow.on.workflow_call.outputs.selected_beta_version.value).toBe(
      '${{ jobs.publish.outputs.selected_beta_version }}'
    );
    expect(workflow.on.workflow_call.outputs.selected_beta_stage.value).toBe(
      '${{ jobs.publish.outputs.selected_beta_stage }}'
    );
    expect(workflow.on.workflow_call.outputs.selected_stable_version.value).toBe(
      '${{ jobs.publish.outputs.selected_stable_version }}'
    );
    expect(workflow.on.workflow_call.outputs.selected_stable_stage.value).toBe(
      '${{ jobs.publish.outputs.selected_stable_stage }}'
    );
    expect(workflow.jobs.publish.outputs.selected_beta_version).toBe(
      '${{ steps.publish_index.outputs.selected_beta_version }}'
    );
    expect(workflow.jobs.publish.outputs.selected_beta_stage).toBe(
      '${{ steps.publish_index.outputs.selected_beta_stage }}'
    );
    expect(workflow.jobs.publish.outputs.selected_stable_version).toBe(
      '${{ steps.publish_index.outputs.selected_stable_version }}'
    );
    expect(workflow.jobs.publish.outputs.selected_stable_stage).toBe(
      '${{ steps.publish_index.outputs.selected_stable_stage }}'
    );
    const step = workflow.jobs.publish.steps.find((step) => step.id === 'publish_index');
    expect(step.name).toBe('Reconcile aliases and publish index last');
    expect(step.env.DRY_RUN).toBe('${{ inputs.dry_run }}');
    expect(step.env.ALLOW_V2_BETA).toBe('${{ inputs.allow_v2_beta }}');
    expect(step.env.V2_CHANNEL).toBe('${{ inputs.v2_channel }}');
    expect(step.env.ALLOW_V2_CHANNEL_DRY_RUN).toBe('${{ inputs.allow_v2_channel_dry_run }}');
    expect(step.run).toContain('allow_v2_channel_dry_run requires dry_run=true');
    expect(step.run).toContain('[ "${V2_CHANNEL}" = "rc" ]');
    expect(step.run).toContain('[ "${V2_CHANNEL}" = "stable" ]');
    expect(step.run).toContain('--plan-output "${plan_path}"');
    expect(step.run).toContain('selected_beta_version=');
    expect(step.run).toContain('selected_beta_stage=');
    expect(step.run).toContain('selected_stable_version=');
    expect(step.run).toContain('selected_stable_stage=');
    expect(step.run).toContain('publish-update-index.mjs');
  });

  it.each([
    ['v1-stable', 'refs/heads/main', 'false', '', '', true, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'true', '', '', true, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'false', 'v1.14.11', '', true, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'false', '', 'v1.14.11', true, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'false', 'v1.14.12-rc.1', '', true, 'v1', ''],
    ['v1-stable', 'refs/heads/v2', 'false', '', '', false, 'v1', ''],
    ['v1-stable', 'refs/heads/v2', 'true', '', '', false, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'false', 'v2.0.0-beta.2', '', false, 'v1', ''],
    ['v1-stable', 'refs/heads/main', 'false', '', 'v2.0.0', false, 'v1', ''],
    ['v2-beta', 'refs/heads/v2', 'false', '', '', true, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/v2', 'true', '', '', true, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/v2', 'false', 'v2.0.0-beta.2', '', true, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/v2', 'false', '', 'v2.0.0-beta.2', true, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/v2', 'false', 'v1.14.11', '', false, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/v2', 'false', 'v2.0.0-rc.1', '', false, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/main', 'true', '', '', false, 'v2', 'beta'],
    ['v2-beta', 'refs/heads/main', 'false', '', '', false, 'v2', 'beta'],
    ['v2-rc', 'refs/heads/main', 'true', '', '', true, 'v2', 'rc'],
    ['v2-rc', 'refs/heads/main', 'true', 'v2.0.0-rc.2', '', true, 'v2', 'rc'],
    ['v2-rc', 'refs/heads/main', 'false', '', '', true, 'v2', 'rc'],
    ['v2-rc', 'refs/heads/v2', 'true', '', '', false, 'v2', 'rc'],
    ['v2-rc', 'refs/heads/v2', 'false', '', '', false, 'v2', 'rc'],
    ['v2-stable', 'refs/heads/main', 'true', '', '', true, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'true', 'v2.0.1', '', true, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'false', '', '', true, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'false', 'v2.0.1', '', true, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'false', '', 'v2.0.1', true, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'false', 'v2.0.0-rc.1', '', false, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/main', 'false', 'v1.14.11', '', false, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/v2', 'true', '', '', false, 'v2', 'stable'],
    ['v2-stable', 'refs/heads/v2', 'false', '', '', false, 'v2', 'stable'],
  ])(
    'enforces update-index-recovery.yml 1.x and v2 ref/tag boundaries and alias reconciliation: channel=%s ref=%s dry=%s withdraw=%s restore=%s',
    (channel, eventRef, dryRun, withdraw, restore, accepted, expectedMajorLine, expectedV2Channel) => {
      const workflow = parseYaml(readWorkflow('update-index-recovery.yml'));
      expect(workflow.concurrency).toEqual({ group: 'release-publish', 'cancel-in-progress': false });
      expect(workflow.on.workflow_dispatch.inputs.channel).toMatchObject({
        type: 'choice',
        default: 'v1-stable',
        options: ['v1-stable', 'v2-beta', 'v2-rc', 'v2-stable'],
      });
      expect(workflow.on.workflow_dispatch.inputs.dry_run).toMatchObject({ type: 'boolean', default: false });
      expect(workflow.jobs.reconcile.uses).toBe('./.github/workflows/update-index-publish.yml');
      expect(workflow.jobs.reconcile.with.allow_v2_beta).toBe(
        "${{ needs.validate_recovery.outputs.allow_v2_beta == 'true' }}"
      );
      expect(workflow.jobs.reconcile.with.v2_channel).toBe(
        '${{ needs.validate_recovery.outputs.v2_channel }}'
      );
      expect(workflow.jobs.reconcile_v2_beta_aliases.needs).toEqual(['validate_recovery', 'reconcile']);
      expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain("major_line == 'v2'");
      expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain("v2_channel == 'beta'");
      expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain("dry_run != 'true'");
      expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain("selected_beta_version != ''");
      // Post-RC v2-beta recovery points channels.beta at an RC tag: skip the
      // Beta-only alias job at the job gate instead of failing red after the
      // index was already published. The bash guard stays as defense-in-depth.
      expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain(
        "needs.reconcile.outputs.selected_beta_stage == 'beta'"
      );
      const aliasStep = workflow.jobs.reconcile_v2_beta_aliases.steps.find(
        (s) => s.name === 'Reconcile published Beta aliases to selected update-index target'
      );
      expect(aliasStep.env.SELECTED_BETA_VERSION).toBe(
        '${{ needs.reconcile.outputs.selected_beta_version }}'
      );
      expect(aliasStep.env.SELECTED_BETA_STAGE).toBe(
        '${{ needs.reconcile.outputs.selected_beta_stage }}'
      );
      expect(aliasStep.run).toContain('SELECTED_BETA_STAGE');
      expect(aliasStep.run).toContain('publish-v2-oci-tags.sh --reconcile-beta-aliases');
      expect(workflow.jobs.reconcile_v2_stable_aliases.needs).toEqual(['validate_recovery', 'reconcile']);
      expect(workflow.jobs.reconcile_v2_stable_aliases.if).toContain("v2_channel == 'stable'");
      expect(workflow.jobs.reconcile_v2_stable_aliases.if).toContain("selected_stable_version != ''");
      expect(workflow.jobs.reconcile_v2_stable_aliases.if).toContain("selected_stable_stage == 'stable'");
      const stableAliasStep = workflow.jobs.reconcile_v2_stable_aliases.steps.find(
        (s) => s.name === 'Reconcile published Stable aliases to selected update-index target'
      );
      expect(stableAliasStep.run).toContain('publish-v2-oci-tags.sh --reconcile-stable-aliases');
      expect(workflow.jobs.promote_v2_github_latest.needs).toEqual([
        'validate_recovery',
        'reconcile',
        'reconcile_v2_stable_aliases',
      ]);
      expect(workflow.jobs.promote_v2_github_latest.if).toContain(
        "needs.reconcile_v2_stable_aliases.result == 'success'"
      );
      const script = workflow.jobs.validate_recovery.steps.find((s) => s.id === 'policy').run;
      const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-index-recovery-'));
      try {
        const outputPath = path.join(scratch, 'output');
        const result = spawnSync('bash', ['-c', script], {
          cwd: repoRoot,
          encoding: 'utf8',
          env: {
            ...process.env,
            EVENT_REF: eventRef,
            CHANNEL: channel,
            DRY_RUN: dryRun,
            WITHDRAW_RELEASE: withdraw,
            RESTORE_RELEASE: restore,
            GITHUB_OUTPUT: outputPath,
          },
        });
        expect(result.status === 0, result.stderr).toBe(accepted);
        if (accepted) {
          const out = readFileSync(outputPath, 'utf8');
          expect(out).toContain(`channel=${channel}`);
          expect(out).toContain(`major_line=${expectedMajorLine}`);
          expect(out).toContain(`v2_channel=${expectedV2Channel}`);
          expect(out).toContain(`dry_run=${dryRun}`);
          expect(out).toContain(
            `allow_v2_beta=${channel === 'v2-beta' || channel === 'v2-rc' || channel === 'v2-stable' ? 'true' : 'false'}`
          );
          expect(out).toContain('allow_v2_channel_dry_run=false');
        }
      } finally {
        rmSync(scratch, { recursive: true, force: true });
      }
    }
  );

  it('fails closed in update-index-recovery.yml Beta-only alias reconciliation when selected_beta_stage is non-Beta (T08 / F04)', () => {
    const workflow = parseYaml(readWorkflow('update-index-recovery.yml'));
    const aliasStep = workflow.jobs.reconcile_v2_beta_aliases.steps.find(
      (s) => s.name === 'Reconcile published Beta aliases to selected update-index target'
    );
    for (const [stage, version] of [
      ['rc', 'v2.0.0-rc.1'],
      ['stable', 'v2.0.0'],
      ['', 'v2.0.0-beta.5'],
    ]) {
      const result = spawnSync('bash', ['-c', aliasStep.run], {
        cwd: repoRoot,
        encoding: 'utf8',
        env: {
          ...process.env,
          SELECTED_BETA_STAGE: stage,
          SELECTED_BETA_VERSION: version,
        },
      });
      expect(result.status, `stage=${stage} version=${version}`).not.toBe(0);
      expect(result.stderr).toContain('Beta-only OCI alias reconciliation requires selected_beta_stage=beta');
    }
  });

  it('fails closed in update-index-recovery.yml Stable-only alias reconciliation when selected_stable_stage is non-Stable', () => {
    const workflow = parseYaml(readWorkflow('update-index-recovery.yml'));
    const stableAliasStep = workflow.jobs.reconcile_v2_stable_aliases.steps.find(
      (s) => s.name === 'Reconcile published Stable aliases to selected update-index target'
    );
    for (const [stage, version] of [
      ['beta', 'v2.0.0-beta.5'],
      ['rc', 'v2.0.0-rc.1'],
      ['', 'v2.0.0'],
    ]) {
      const result = spawnSync('bash', ['-c', stableAliasStep.run], {
        cwd: repoRoot,
        encoding: 'utf8',
        env: {
          ...process.env,
          SELECTED_STABLE_STAGE: stage,
          SELECTED_STABLE_VERSION: version,
        },
      });
      expect(result.status, `stage=${stage} version=${version}`).not.toBe(0);
      expect(result.stderr).toContain('Stable-only OCI alias reconciliation requires selected_stable_stage=stable');
    }
  });

  it('enforces failed-run provenance, pre-push checkpoint persistence, and immutable failed-run artifact reuse in release-publish-recovery.yml (T01, T02, T04, T09)', () => {
    const raw = readWorkflow('release-publish-recovery.yml');
    expect(raw).not.toContain('R1-2');
    const workflow = parseYaml(raw);
    expect(workflow.concurrency).toEqual({ group: 'release-publish', 'cancel-in-progress': false });
    expect(workflow.on.workflow_dispatch.inputs.dry_run).toMatchObject({ type: 'boolean', default: false });
    expect(workflow.on.workflow_dispatch.inputs.failed_run_attempt).toMatchObject({
      type: 'string',
      required: false,
      default: '',
    });
    expect(workflow.on.workflow_dispatch.inputs.recovery_checkpoint_run_id).toMatchObject({
      type: 'string',
      required: false,
      default: '',
    });
    expect(workflow.on.workflow_dispatch.inputs.recovery_checkpoint_attempt).toMatchObject({
      type: 'string',
      required: false,
      default: '',
    });
    expect(workflow.jobs.prepare_release.outputs.v2_failed_run_attempt).toContain(
      'steps.v2_source.outputs.failed_run_attempt'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_release_assets_artifact_id).toContain(
      'steps.v2_source.outputs.release_assets_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_release_assets_artifact_name).toContain(
      'steps.v2_source.outputs.release_assets_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_release_assets_producer_attempt).toContain(
      'steps.v2_source.outputs.release_assets_producer_attempt'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_candidate_artifact_id).toContain(
      'steps.v2_source.outputs.embedded_candidate_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_candidate_artifact_name).toContain(
      'steps.v2_source.outputs.embedded_candidate_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_candidate_producer_attempt).toContain(
      'steps.v2_source.outputs.embedded_candidate_producer_attempt'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_oci_slim_artifact_id).toContain(
      'steps.v2_source.outputs.embedded_oci_slim_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_oci_slim_artifact_name).toContain(
      'steps.v2_source.outputs.embedded_oci_slim_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_oci_full_artifact_id).toContain(
      'steps.v2_source.outputs.embedded_oci_full_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_embedded_oci_full_artifact_name).toContain(
      'steps.v2_source.outputs.embedded_oci_full_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_release_bundle_artifact_id).toContain(
      'steps.v2_source.outputs.release_bundle_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_release_bundle_artifact_name).toContain(
      'steps.v2_source.outputs.release_bundle_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_allow_fresh_oci_build).toContain(
      'steps.v2_source.outputs.allow_fresh_oci_build'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_run_id).toContain(
      'steps.v2_source.outputs.checkpoint_run_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_run_attempt).toContain(
      'steps.v2_source.outputs.checkpoint_run_attempt'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_producer_attempt).toContain(
      'steps.v2_source.outputs.checkpoint_producer_attempt'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_artifact_id).toContain(
      'steps.v2_source.outputs.checkpoint_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_artifact_name).toContain(
      'steps.v2_source.outputs.checkpoint_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_oci_slim_artifact_id).toContain(
      'steps.v2_source.outputs.checkpoint_oci_slim_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_oci_slim_artifact_name).toContain(
      'steps.v2_source.outputs.checkpoint_oci_slim_artifact_name'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_oci_full_artifact_id).toContain(
      'steps.v2_source.outputs.checkpoint_oci_full_artifact_id'
    );
    expect(workflow.jobs.prepare_release.outputs.v2_checkpoint_oci_full_artifact_name).toContain(
      'steps.v2_source.outputs.checkpoint_oci_full_artifact_name'
    );
    const v2SourceStep = workflow.jobs.prepare_release.steps.find((s) => s.id === 'v2_source');
    expect(v2SourceStep.run).toContain('bin/release/verify-v2-recovery-source.mjs');
    expect(v2SourceStep.run).toContain('--failed-run-id "${FAILED_RUN_ID}"');
    expect(v2SourceStep.run).toContain('--failed-run-attempt "${FAILED_RUN_ATTEMPT}"');
    expect(v2SourceStep.run).toContain('--recovery-checkpoint-run-id "${RECOVERY_CHECKPOINT_RUN_ID}"');
    expect(v2SourceStep.run).toContain('--checkpoint-run-attempt "${RECOVERY_CHECKPOINT_ATTEMPT}"');
    expect(v2SourceStep.run).toContain('--verify-checkpoint-dir');
    for (const expectedFlag of [
      '--expected-failed-run-attempt "${failed_run_attempt}"',
      '--expected-release-assets-artifact-id "${release_assets_artifact_id}"',
      '--expected-release-assets-artifact-name "${release_assets_artifact_name}"',
      '--expected-release-assets-producer-attempt "${release_assets_producer_attempt}"',
    ]) {
      expect(v2SourceStep.run, `prepare_release v2_source missing ${expectedFlag}`).toContain(expectedFlag);
    }
    const dryRunStep = workflow.jobs.prepare_release.steps.find(
      (s) => s.name === 'Validate recovery dry-run policy and provenance'
    );
    expect(dryRunStep.run).toContain('--verify-checkpoint-dir');
    expect(dryRunStep.run).toContain('--expected-failed-run-attempt');
    expect(dryRunStep.run).toContain('--expected-release-assets-artifact-id');
    expect(dryRunStep.run).toContain('--expected-release-assets-artifact-name');
    expect(dryRunStep.run).toContain('--expected-release-assets-producer-attempt');
    expect(workflow.jobs.recover_v2_beta_release.env.RELEASE_ASSETS_PRODUCER_ATTEMPT).toBe(
      '${{ needs.prepare_release.outputs.v2_release_assets_producer_attempt }}'
    );
    expect(workflow.jobs.recover_v2_beta_release.permissions).toEqual({
      actions: 'read',
      contents: 'write',
      packages: 'write',
    });
    expect(workflow.jobs.recover_v2_beta_release.if).toContain("release_major == '2'");
    expect(workflow.jobs.recover_v2_beta_release.if).toContain("release_channel == 'beta'");
    expect(workflow.jobs.recover_v2_beta_release.if).toContain("dry_run != 'true'");
    const v2Steps = workflow.jobs.recover_v2_beta_release.steps;
    const downloadStep = v2Steps.find(
      (s) => s.name === 'Download and verify immutable v2 Beta artifacts from failed run'
    );
    expect(downloadStep.run).toContain('/actions/artifacts/${artifact_id}/zip');
    expect(downloadStep.run).toContain('--verify-release-assets-dir');
    expect(downloadStep.run).toContain('--verify-checkpoint-dir');
    for (const expectedFlag of [
      '--expected-failed-run-attempt "${FAILED_RUN_ATTEMPT}"',
      '--expected-release-assets-artifact-id "${RELEASE_ASSETS_ARTIFACT_ID}"',
      '--expected-release-assets-artifact-name "${RELEASE_ASSETS_ARTIFACT_NAME}"',
      '--expected-release-assets-producer-attempt "${RELEASE_ASSETS_PRODUCER_ATTEMPT}"',
    ]) {
      expect(downloadStep.run, `recover_v2_beta_release download missing ${expectedFlag}`).toContain(expectedFlag);
    }
    expect(downloadStep.run).toContain('--verify-oci-archive');
    expect(downloadStep.run).toContain('verify-embedded-candidate.py');
    expect(downloadStep.run).toContain('extractSlotMetadataFromArchive');
    expect(downloadStep.run).toContain('allowEphemeralSlotKey: false');
    expect(downloadStep.run).toContain('validateV2Pairing');
    const ociRecoveryStep = v2Steps.find((s) => s.id === 'oci_recovery');
    expect(ociRecoveryStep.run).toContain('REGISTRY_OPERATION=reuse');
    expect(ociRecoveryStep.run).toContain('REGISTRY_OPERATION=recover');
    expect(ociRecoveryStep.run).toContain('REGISTRY_OPERATION=probe-absent');
    expect(ociRecoveryStep.run).toContain('SLIM_OCI_LAYOUT=');
    expect(ociRecoveryStep.run).toContain('FULL_OCI_LAYOUT=');
    expect(ociRecoveryStep.run).toContain('recovered_from_oci_archive');
    expect(ociRecoveryStep.run).toContain('needs_fresh_oci_build=false');

    // F01: Fresh OCI build MUST persist recovery checkpoint + OCI archives BEFORE first remote OCI push.
    const freshBuildIdx = v2Steps.findIndex(
      (s) => s.name === 'Build and verify fresh v2 Beta Embedded OCI candidate + recovery checkpoint'
    );
    const cpMetaUploadIdx = v2Steps.findIndex(
      (s) => s.name === 'Upload v2 Beta recovery checkpoint metadata'
    );
    const cpSlimUploadIdx = v2Steps.findIndex(
      (s) => s.name === 'Upload v2 Beta recovery slim OCI archive'
    );
    const cpFullUploadIdx = v2Steps.findIndex(
      (s) => s.name === 'Upload v2 Beta recovery full OCI archive'
    );
    const freshPublishIdx = v2Steps.findIndex(
      (s) => s.name === 'Publish immutable v2 Beta single-image exact OCI tags from persisted checkpoint'
    );
    expect(freshBuildIdx).toBeGreaterThan(-1);
    expect(cpMetaUploadIdx).toBeGreaterThan(freshBuildIdx);
    expect(cpSlimUploadIdx).toBeGreaterThan(cpMetaUploadIdx);
    expect(cpFullUploadIdx).toBeGreaterThan(cpSlimUploadIdx);
    expect(freshPublishIdx).toBeGreaterThan(cpFullUploadIdx);
    for (const idx of [freshBuildIdx, cpMetaUploadIdx, cpSlimUploadIdx, cpFullUploadIdx, freshPublishIdx]) {
      expect(v2Steps[idx].if).toBe("steps.oci_recovery.outputs.needs_fresh_oci_build == 'true'");
    }
    expect(v2Steps[freshBuildIdx].run).not.toMatch(/publish-v2-oci-tags\.sh|skopeo|--push|docker push/);
    expect(v2Steps[freshBuildIdx].run).toContain('createReadStream');
    expect(v2Steps[freshBuildIdx].run).toContain('recovery-checkpoint.json');
    expect(v2Steps[freshBuildIdx].run).toContain('original_failed_run_id');
    expect(v2Steps[freshBuildIdx].run).toContain('recovery_run_attempt');
    expect(v2Steps[freshBuildIdx].run).toContain('schema_version: 2');
    expect(v2Steps[freshBuildIdx].run).toContain('original_failed_run_attempt');
    expect(v2Steps[freshBuildIdx].run).toContain('original_release_assets_artifact_id');
    expect(v2Steps[freshBuildIdx].run).toContain('original_release_assets_artifact_name');
    expect(v2Steps[freshBuildIdx].run).toContain('original_release_assets_producer_attempt');
    for (const expectedFlag of [
      '--expected-failed-run-attempt "${FAILED_RUN_ATTEMPT}"',
      '--expected-release-assets-artifact-id "${RELEASE_ASSETS_ARTIFACT_ID}"',
      '--expected-release-assets-artifact-name "${RELEASE_ASSETS_ARTIFACT_NAME}"',
      '--expected-release-assets-producer-attempt "${RELEASE_ASSETS_PRODUCER_ATTEMPT}"',
    ]) {
      expect(v2Steps[freshBuildIdx].run, `recover_v2_beta_release fresh build missing ${expectedFlag}`).toContain(
        expectedFlag
      );
    }
    expect(v2Steps[cpMetaUploadIdx].with.name).toBe(
      'embedded-recovery-checkpoint-${{ inputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(v2Steps[cpMetaUploadIdx].with.overwrite).toBe(false);
    expect(v2Steps[cpSlimUploadIdx].with.name).toBe(
      'embedded-recovery-oci-slim-${{ inputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(v2Steps[cpSlimUploadIdx].with.overwrite).toBe(false);
    expect(v2Steps[cpFullUploadIdx].with.name).toBe(
      'embedded-recovery-oci-full-${{ inputs.release_tag }}-attempt-${{ github.run_attempt }}'
    );
    expect(v2Steps[cpFullUploadIdx].with.overwrite).toBe(false);
    expect(v2Steps[freshPublishIdx].env.REGISTRY_OPERATION).toBe('publish');
    expect(v2Steps[freshPublishIdx].run).toContain('publish-v2-oci-tags.sh');

    for (const setupName of ['Setup Go for fresh v2 Beta OCI recovery build', 'Set up QEMU', 'Set up Docker Buildx']) {
      const step = v2Steps.find((s) => s.name === setupName);
      expect(step.if, setupName).toBe("steps.oci_recovery.outputs.needs_fresh_oci_build == 'true'");
    }
    const v2JobText = jobBlock(raw, 'recover_v2_beta_release');
    expect(v2JobText).not.toContain('package-native.sh');
    expect(v2JobText).not.toContain('package-cpamp-slot.mjs');
    expect(v2JobText).not.toContain('--allow-ephemeral-slot-key');
    expect(v2JobText).toContain('make_latest: false');
    expect(v2JobText).toContain('"make_latest":"false"');
    expect(workflow.jobs.publish_update_index.uses).toBe('./.github/workflows/update-index-publish.yml');
    expect(workflow.jobs.publish_update_index.with.allow_v2_beta).toBe("${{ needs.prepare_release.outputs.release_major == '2' }}");
    expect(workflow.jobs.publish_update_index.with.v2_channel).toBe('${{ needs.prepare_release.outputs.release_channel }}');
    expect(workflow.jobs.reconcile_v2_beta_aliases.if).toContain("release_channel == 'beta'");
    expect(workflow.jobs.reconcile_v2_beta_aliases.if).not.toContain("release_channel == 'rc'");
    expect(workflow.jobs.reconcile_v2_beta_aliases.if).not.toContain("release_channel == 'stable'");
    expect(workflow.jobs.reconcile_v2_beta_aliases.env.GITHUB_SHA).toBe('${{ needs.prepare_release.outputs.release_sha }}');
    // GA-02: v2 recovery widens to beta+rc+stable for prepare/recover/index, while keeping Beta aliases Beta-only and adding Stable aliases + Phase-2 GitHub Latest promotion.
    expect(workflow.jobs.prepare_release.steps.find((s) => s.id === 'v2_source').if).toContain("release_channel == 'rc'");
    expect(workflow.jobs.prepare_release.steps.find((s) => s.id === 'v2_source').if).toContain("release_channel == 'stable'");
    expect(workflow.jobs.recover_v2_beta_release.if).toContain("release_channel == 'rc'");
    expect(workflow.jobs.recover_v2_beta_release.if).toContain("release_channel == 'stable'");
    expect(v2JobText).toContain("prerelease: ${{ needs.prepare_release.outputs.prerelease == 'true' }}");
    expect(v2JobText).toContain('--expected-make-latest false');
    expect(workflow.jobs.publish_update_index.if).toContain("release_channel == 'rc'");
    expect(workflow.jobs.publish_update_index.if).toContain("release_channel == 'stable'");
    expect(workflow.jobs.reconcile_v2_stable_aliases.needs).toEqual(['prepare_release', 'publish_update_index']);
    expect(workflow.jobs.reconcile_v2_stable_aliases.if).toContain("release_channel == 'stable'");
    expect(workflow.jobs.promote_v2_github_latest.needs).toEqual([
      'prepare_release',
      'publish_update_index',
      'reconcile_v2_stable_aliases',
    ]);
    expect(workflow.jobs.promote_v2_github_latest.if).toContain(
      "needs.reconcile_v2_stable_aliases.result == 'success'"
    );
    expect(workflow.jobs.notify_telegram.if).toContain("needs.prepare_release.outputs.release_channel == 'rc'");
    expect(workflow.jobs.notify_telegram.if).toContain(
      "needs.prepare_release.outputs.release_channel == 'stable' && needs.reconcile_v2_stable_aliases.result == 'success' && needs.promote_v2_github_latest.result == 'success'"
    );
    const policyScript = workflow.jobs.prepare_release.steps.find((s) => s.id === 'policy').run;
    const cases = [
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '', '', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', 'abc', '', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '', '', '', '', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '1', '', '', '', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '0', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', 'bad', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', '', '1', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '', '67890', '', '', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '1', '', '54321', '2', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '1', '', '54321', '0', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '1', '', '', '2', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '', '', '12345', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '', '', 'bad-cp', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', '', '', '', '54321', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', '12345', '1', '', '54321', '1', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'true', '12345', '', 'bad', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'false', 'false', '12345', '', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', '', '', '', '', '', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', '12345', '', '', '', '', true],
      ['v2.0.0-beta.5', 'refs/heads/v2', 'true', 'false', 'not-a-run', '', '', '', '', false],
      ['v2.0.0-beta.5', 'refs/heads/main', 'true', 'false', '', '', '', '', '', false],
      ['v2.0.0-rc.1', 'refs/heads/main', 'true', 'false', '', '', '', '', '', true],
      ['v2.0.0-rc.1', 'refs/heads/main', 'true', 'false', '12345', '1', '', '', '', true],
      ['v2.0.0-rc.1', 'refs/heads/main', 'true', 'false', '12345', '', '', '54321', '', true],
      ['v2.0.0-rc.1', 'refs/heads/main', 'false', 'true', '12345', '', '', '', '', true],
      ['v2.0.0-rc.1', 'refs/heads/main', 'false', 'false', '12345', '', '', '', '', false],
      ['v2.0.0-rc.1', 'refs/heads/v2', 'true', 'false', '', '', '', '', '', false],
      ['v2.0.0-rc.1', 'refs/heads/v2', 'false', 'true', '12345', '', '', '', '', false],
      ['v2.0.0', 'refs/heads/main', 'true', 'false', '', '', '', '', '', true],
      ['v2.0.0', 'refs/heads/main', 'true', 'false', '12345', '1', '', '', '', true],
      ['v2.0.0', 'refs/heads/main', 'true', 'false', '12345', '', '', '54321', '', true],
      ['v2.0.0', 'refs/heads/main', 'false', 'true', '12345', '', '', '', '', true],
      ['v2.0.0', 'refs/heads/main', 'false', 'true', '12345', '1', '', '54321', '1', true],
      ['v2.0.0', 'refs/heads/main', 'false', 'false', '12345', '', '', '', '', false],
      ['v2.0.0', 'refs/heads/v2', 'true', 'false', '', '', '', '', '', false],
      ['v2.0.0', 'refs/heads/v2', 'false', 'true', '12345', '', '', '', '', false],
      ['v1.14.12', 'refs/heads/main', 'false', 'true', '12345', '', '67890', '', '', true],
      ['v1.14.12', 'refs/heads/main', 'false', 'true', '12345', '1', '67890', '', '', false],
      ['v1.14.12', 'refs/heads/main', 'false', 'true', '12345', '', '67890', '54321', '', false],
      ['v1.14.12', 'refs/heads/main', 'false', 'true', '', '', '67890', '', '', false],
      ['v1.14.12', 'refs/heads/main', 'false', 'true', '12345', '', '', '', '', false],
      ['v1.14.12', 'refs/heads/v2', 'true', 'false', '', '', '', '', '', false],
    ];
    const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-release-recovery-policy-'));
    try {
      for (const [
        tag,
        eventRef,
        dryRun,
        confirmPublish,
        failedRunId,
        failedRunAttempt,
        artifactId,
        cpRunId,
        cpAttempt,
        accepted,
      ] of cases) {
        const outputPath = path.join(
          scratch,
          `out-${tag}-${dryRun}-${confirmPublish}-${failedRunId}-${failedRunAttempt}-${artifactId}-${cpRunId}-${cpAttempt}`
        );
        const result = spawnSync('bash', ['-c', policyScript], {
          cwd: repoRoot,
          encoding: 'utf8',
          env: {
            ...process.env,
            RELEASE_TAG: tag,
            EVENT_REF: eventRef,
            DRY_RUN: dryRun,
            CONFIRM_PUBLISH: confirmPublish,
            FAILED_RUN_ID: failedRunId,
            FAILED_RUN_ATTEMPT: failedRunAttempt,
            ARTIFACT_ID: artifactId,
            RECOVERY_CHECKPOINT_RUN_ID: cpRunId,
            RECOVERY_CHECKPOINT_ATTEMPT: cpAttempt,
            GITHUB_OUTPUT: outputPath,
          },
        });
        expect(
          result.status === 0,
          `${tag} ${eventRef} dry=${dryRun} run=${failedRunId}#${failedRunAttempt} artifact=${artifactId} cp=${cpRunId}#${cpAttempt}: ${result.stderr}`
        ).toBe(accepted);
      }
    } finally {
      rmSync(scratch, { recursive: true, force: true });
    }
  }, 20_000);

  it('verifies attempt-scoped provenance, checkpoint binding, stale cross-attempt rejection, and minimum recovery contract diagnostics (F01, F02, F03, F05 / T01, T06, T07)', async () => {
    const {
      MINIMUM_V2_RECOVERY_CONTRACT,
      RECOVERY_CHECKPOINT_SCHEMA_VERSION,
      verifyV2OciArchiveAgainstEvidence,
      verifyV2RecoveryCheckpoint,
      verifyV2RecoveryCheckpointRecord,
      verifyV2RecoverySource,
      verifyV2ReleaseAssetsLayout,
    } = await import('../bin/release/verify-v2-recovery-source.mjs');
    expect(RECOVERY_CHECKPOINT_SCHEMA_VERSION).toBe(2);
    const releaseTag = 'v2.0.0-beta.5';
    const releaseSha = 'a'.repeat(40);
    const dispatchV2Sha = 'd'.repeat(40);
    const failedRunId = '987654321';
    const checkpointRunId = '999888777';
    const repo = 'cpamp-hq/cpamp';
    const requestedUrls = [];

    const withDefaultTimes = (job, attempt, defaultStart, defaultEnd) => ({
      run_attempt: attempt,
      started_at: defaultStart,
      completed_at: defaultEnd,
      ...job,
    });

    const makeFixture = ({
      runOverride = {},
      latestRunOverride = {},
      workflowOverride = {},
      jobsOverride,
      artifactsOverride,
      artifactDetailOverride = {},
      failedRunAttempt = '',
      cpRunOverride = {},
      latestCpRunOverride = {},
      cpWorkflowOverride = {},
      cpJobsOverride,
      cpArtifactsOverride,
      cpArtifactDetailOverride = {},
      includeCheckpoint = false,
      checkpointRunAttempt = '',
      checkpointRecord = null,
      tag = releaseTag,
    } = {}) => {
      const runAttempt = runOverride.run_attempt ?? 1;
      const latestRunAttempt = latestRunOverride.run_attempt ?? runAttempt;
      const runStartedAt =
        runOverride.run_started_at !== undefined
          ? runOverride.run_started_at
          : runAttempt === 1
            ? '2026-12-10T10:00:00Z'
            : '2026-12-10T12:00:00Z';
      const jobStart = runAttempt === 1 ? '2026-12-10T10:01:00Z' : '2026-12-10T12:01:00Z';
      const jobEnd = runAttempt === 1 ? '2026-12-10T10:15:00Z' : '2026-12-10T12:15:00Z';
      const artifactTime = runAttempt === 1 ? '2026-12-10T10:06:00Z' : '2026-12-10T12:06:00Z';
      const run = {
        id: Number(failedRunId),
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        event: 'push',
        status: 'completed',
        conclusion: 'failure',
        head_sha: releaseSha,
        head_branch: tag,
        run_attempt: runAttempt,
        run_started_at: runStartedAt,
        workflow_id: 42,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
        ...runOverride,
      };
      const latestRun = {
        ...run,
        run_attempt: latestRunAttempt,
        ...latestRunOverride,
      };
      const workflow = {
        id: 42,
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        state: 'active',
        ...workflowOverride,
      };
      const jobs = (
        jobsOverride ?? [
          { name: 'Release preflight', status: 'completed', conclusion: 'success' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success' },
          { name: 'Package v2 release assets', status: 'completed', conclusion: 'failure' },
          { name: 'Publish GitHub Release', status: 'completed', conclusion: 'skipped' },
        ]
      ).map((job) => withDefaultTimes(job, runAttempt, jobStart, jobEnd));
      const artifacts =
        artifactsOverride ?? [
          { id: 1001, name: `release-assets-${tag}-attempt-${runAttempt}`, size_in_bytes: 50000, created_at: artifactTime },
          { id: 1002, name: `embedded-candidate-${tag}-attempt-${runAttempt}`, size_in_bytes: 8000, created_at: artifactTime },
          { id: 1004, name: `embedded-oci-slim-${tag}-attempt-${runAttempt}`, size_in_bytes: 120000, created_at: artifactTime },
          { id: 1005, name: `embedded-oci-full-${tag}-attempt-${runAttempt}`, size_in_bytes: 140000, created_at: artifactTime },
        ];

      const cpRunAttempt = cpRunOverride.run_attempt ?? 1;
      const latestCpRunAttempt = latestCpRunOverride.run_attempt ?? cpRunAttempt;
      const cpRunStartedAt =
        cpRunOverride.run_started_at !== undefined
          ? cpRunOverride.run_started_at
          : cpRunAttempt === 1
            ? '2026-12-10T11:00:00Z'
            : '2026-12-10T12:00:00Z';
      const cpJobStart = cpRunAttempt === 1 ? '2026-12-10T11:01:00Z' : '2026-12-10T12:01:00Z';
      const cpJobEnd = cpRunAttempt === 1 ? '2026-12-10T11:15:00Z' : '2026-12-10T12:15:00Z';
      const cpArtifactTime = cpRunAttempt === 1 ? '2026-12-10T11:05:30Z' : '2026-12-10T12:05:30Z';
      const cpRun = {
        id: Number(checkpointRunId),
        path: '.github/workflows/release-publish-recovery.yml',
        name: 'Recover Release Publication',
        event: 'workflow_dispatch',
        status: 'completed',
        conclusion: 'failure',
        head_sha: dispatchV2Sha,
        head_branch: 'v2',
        run_attempt: cpRunAttempt,
        run_started_at: cpRunStartedAt,
        workflow_id: 99,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
        ...cpRunOverride,
      };
      const latestCpRun = {
        ...cpRun,
        run_attempt: latestCpRunAttempt,
        ...latestCpRunOverride,
      };
      const cpWorkflow = {
        id: 99,
        path: '.github/workflows/release-publish-recovery.yml',
        name: 'Recover Release Publication',
        state: 'active',
        ...cpWorkflowOverride,
      };
      const cpJobs = (
        cpJobsOverride ?? [
          { name: 'Validate and prepare GitHub Release', status: 'completed', conclusion: 'success' },
          { name: 'Recover v2 Beta single-image, MWN native, and GitHub Prerelease', status: 'completed', conclusion: 'failure' },
        ]
      ).map((job) => withDefaultTimes(job, cpRunAttempt, cpJobStart, cpJobEnd));
      const cpArtifacts =
        cpArtifactsOverride ?? [
          { id: 2001, name: `embedded-recovery-checkpoint-${tag}-attempt-${cpRunAttempt}`, size_in_bytes: 9000, created_at: cpArtifactTime },
          { id: 2002, name: `embedded-recovery-oci-slim-${tag}-attempt-${cpRunAttempt}`, size_in_bytes: 120000, created_at: cpArtifactTime },
          { id: 2003, name: `embedded-recovery-oci-full-${tag}-attempt-${cpRunAttempt}`, size_in_bytes: 140000, created_at: cpArtifactTime },
        ];

      const fetchImpl = async (url) => {
        requestedUrls.push(url);
        const response = (payload, status = 200) =>
          new Response(JSON.stringify(payload), { status });
        if (url.endsWith(`/actions/runs/${failedRunId}`)) return response(latestRun);
        if (url.endsWith(`/actions/runs/${failedRunId}/attempts/${runAttempt}`)) return response(run);
        if (url.endsWith(`/actions/workflows/${run.workflow_id}`)) return response(workflow);
        if (url.includes(`/actions/runs/${failedRunId}/attempts/${runAttempt}/jobs`)) {
          return response({ total_count: jobs.length, jobs });
        }
        if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) {
          return response({ total_count: artifacts.length, artifacts });
        }
        if (url.endsWith(`/actions/runs/${checkpointRunId}`)) return response(latestCpRun);
        if (url.endsWith(`/actions/runs/${checkpointRunId}/attempts/${cpRunAttempt}`)) return response(cpRun);
        if (url.endsWith(`/actions/workflows/${cpRun.workflow_id}`)) return response(cpWorkflow);
        if (url.includes(`/actions/runs/${checkpointRunId}/attempts/${cpRunAttempt}/jobs`)) {
          return response({ total_count: cpJobs.length, jobs: cpJobs });
        }
        if (url.includes(`/actions/runs/${checkpointRunId}/artifacts`)) {
          return response({ total_count: cpArtifacts.length, artifacts: cpArtifacts });
        }
        const artifactMatch = /\/actions\/artifacts\/(\d+)$/.exec(url);
        if (artifactMatch) {
          const idNum = Number(artifactMatch[1]);
          const found = artifacts.find((entry) => entry.id === idNum);
          if (found) {
            return response({
              ...found,
              expired: false,
              updated_at: found.created_at,
              workflow_run: { id: Number(failedRunId), head_sha: releaseSha },
              ...(artifactDetailOverride[found.id] ?? {}),
            });
          }
          const foundCp = cpArtifacts.find((entry) => entry.id === idNum);
          if (foundCp) {
            return response({
              ...foundCp,
              expired: false,
              updated_at: foundCp.created_at,
              workflow_run: { id: Number(checkpointRunId), head_sha: cpRun.head_sha },
              ...(cpArtifactDetailOverride[foundCp.id] ?? {}),
            });
          }
          return response({}, 404);
        }
        return response({}, 404);
      };
      return {
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag: tag,
        releaseSha,
        failedRunId,
        ...(failedRunAttempt ? { failedRunAttempt } : {}),
        ...(includeCheckpoint ? { recoveryCheckpointRunId: checkpointRunId } : {}),
        ...(checkpointRunAttempt ? { checkpointRunAttempt } : {}),
        ...(checkpointRecord ? { checkpointRecord } : {}),
        fetchImpl,
      };
    };

    // Valid post-OCI failure (Docker succeeded, Package failed): reuses attempt-1 release-assets + embedded-candidate + OCI archives, forbids fresh OCI rebuild.
    const postOci = await verifyV2RecoverySource(makeFixture());
    expect(postOci).toMatchObject({
      failed_run_id: failedRunId,
      failed_run_attempt: 1,
      run_attempt: 1,
      release_tag: releaseTag,
      release_sha: releaseSha,
      docker_job_conclusion: 'success',
      package_job_conclusion: 'failure',
      release_assets_artifact_id: '1001',
      release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
      release_assets_producer_attempt: 1,
      embedded_candidate_artifact_id: '1002',
      embedded_candidate_artifact_name: `embedded-candidate-${releaseTag}-attempt-1`,
      embedded_candidate_producer_attempt: 1,
      embedded_oci_slim_artifact_id: '1004',
      embedded_oci_slim_artifact_name: `embedded-oci-slim-${releaseTag}-attempt-1`,
      embedded_oci_full_artifact_id: '1005',
      embedded_oci_full_artifact_name: `embedded-oci-full-${releaseTag}-attempt-1`,
      has_embedded_oci_archives: true,
      release_bundle_artifact_id: '',
      release_bundle_artifact_name: '',
      allow_fresh_oci_build: false,
    });
    expect(
      requestedUrls.some((u) => u.endsWith(`/actions/runs/${failedRunId}/attempts/1`))
    ).toBe(true);
    expect(
      requestedUrls.some((u) => u.includes(`/actions/runs/${failedRunId}/attempts/1/jobs`))
    ).toBe(true);
    expect(
      requestedUrls.some((u) => /\/actions\/runs\/\d+\/jobs(?:\?|$)/.test(u))
    ).toBe(false);

    // Valid post-package failure (Publish failed): requires v2-release-bundle artifact too and forbids fresh OCI rebuild.
    const postPackage = await verifyV2RecoverySource(
      makeFixture({
        jobsOverride: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success' },
          { name: 'Package v2 release assets', status: 'completed', conclusion: 'success' },
          { name: 'Publish GitHub Release', status: 'completed', conclusion: 'failure' },
        ],
        artifactsOverride: [
          { id: 1001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
          { id: 1002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:06:00Z' },
          { id: 1003, name: `v2-release-bundle-${releaseTag}-attempt-1`, size_in_bytes: 60000, created_at: '2026-12-10T10:07:00Z' },
        ],
      })
    );
    expect(postPackage.release_bundle_artifact_id).toBe('1003');
    expect(postPackage.release_bundle_artifact_name).toBe(`v2-release-bundle-${releaseTag}-attempt-1`);
    expect(postPackage.allow_fresh_oci_build).toBe(false);

    // Valid pre-OCI failure (Inspect failed): allows fresh OCI build ONLY after registry absent probe.
    const preOciJobs = [
      { name: 'Release preflight', status: 'completed', conclusion: 'success' },
      { name: 'Build release assets', status: 'completed', conclusion: 'success' },
      { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure' },
      { name: 'Build and publish Docker images', status: 'completed', conclusion: 'skipped' },
    ];
    const preOciArtifacts = [
      { id: 1001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
    ];
    const preOci = await verifyV2RecoverySource(
      makeFixture({ jobsOverride: preOciJobs, artifactsOverride: preOciArtifacts })
    );
    expect(preOci.release_assets_artifact_id).toBe('1001');
    expect(preOci.embedded_candidate_artifact_id).toBe('');
    expect(preOci.allow_fresh_oci_build).toBe(true);

    // T01 / F01: Resuming from a failed recovery checkpoint run verifies checkpoint run + attempt-scoped artifacts and forces allow_fresh_oci_build=false!
    const withCheckpoint = await verifyV2RecoverySource(
      makeFixture({
        jobsOverride: preOciJobs,
        artifactsOverride: preOciArtifacts,
        includeCheckpoint: true,
        cpRunOverride: { run_attempt: 2, run_started_at: '2026-12-10T12:00:00Z' },
        cpArtifactsOverride: [
          { id: 2001, name: `embedded-recovery-checkpoint-${releaseTag}-attempt-2`, size_in_bytes: 9000, created_at: '2026-12-10T12:05:00Z' },
          { id: 2002, name: `embedded-recovery-oci-slim-${releaseTag}-attempt-2`, size_in_bytes: 120000, created_at: '2026-12-10T12:05:30Z' },
          { id: 2003, name: `embedded-recovery-oci-full-${releaseTag}-attempt-2`, size_in_bytes: 140000, created_at: '2026-12-10T12:06:00Z' },
        ],
      })
    );
    expect(withCheckpoint).toMatchObject({
      failed_run_id: failedRunId,
      failed_run_attempt: 1,
      allow_fresh_oci_build: false,
      checkpoint_run_id: checkpointRunId,
      checkpoint_run_attempt: 2,
      checkpoint_producer_attempt: 2,
      checkpoint_head_sha: dispatchV2Sha,
      checkpoint_artifact_id: '2001',
      checkpoint_artifact_name: `embedded-recovery-checkpoint-${releaseTag}-attempt-2`,
      checkpoint_oci_slim_artifact_id: '2002',
      checkpoint_oci_slim_artifact_name: `embedded-recovery-oci-slim-${releaseTag}-attempt-2`,
      checkpoint_oci_full_artifact_id: '2003',
      checkpoint_oci_full_artifact_name: `embedded-recovery-oci-full-${releaseTag}-attempt-2`,
    });

    // Reject checkpoint run pointing to wrong workflow, non-v2 branch, success conclusion, or missing checkpoint OCI archive.
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          jobsOverride: preOciJobs,
          artifactsOverride: preOciArtifacts,
          includeCheckpoint: true,
          cpRunOverride: { path: '.github/workflows/release.yml' },
        })
      )
    ).rejects.toThrow(/release-publish-recovery\.yml/);
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          jobsOverride: preOciJobs,
          artifactsOverride: preOciArtifacts,
          includeCheckpoint: true,
          cpRunOverride: { head_branch: 'main' },
        })
      )
    ).rejects.toThrow(/head_branch.*must be v2/);
    // GA-02: the RC checkpoint run is a workflow_dispatch on refs/heads/main, so
    // an RC tag accepts a main-headed checkpoint run and rejects a v2-headed one.
    const rcTag = 'v2.0.0-rc.1';
    const rcJobs = [
      { name: 'Release preflight', status: 'completed', conclusion: 'success' },
      { name: 'Build release assets', status: 'completed', conclusion: 'success' },
      { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure' },
      { name: 'Build and publish Docker images', status: 'completed', conclusion: 'skipped' },
    ];
    const rcArtifacts = [
      { id: 7001, name: `release-assets-${rcTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
    ];
    const rcCheckpoint = await verifyV2RecoverySource(
      makeFixture({
        tag: rcTag,
        jobsOverride: rcJobs,
        artifactsOverride: rcArtifacts,
        includeCheckpoint: true,
        cpRunOverride: { head_branch: 'main', head_sha: dispatchV2Sha },
      })
    );
    expect(rcCheckpoint).toMatchObject({
      release_tag: rcTag,
      checkpoint_head_sha: dispatchV2Sha,
      checkpoint_run_attempt: 1,
    });
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          tag: rcTag,
          jobsOverride: rcJobs,
          artifactsOverride: rcArtifacts,
          includeCheckpoint: true,
          cpRunOverride: { head_branch: 'v2', head_sha: dispatchV2Sha },
        })
      )
    ).rejects.toThrow(/head_branch \(v2\) must be main for v2 RC recovery/);
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          jobsOverride: preOciJobs,
          artifactsOverride: preOciArtifacts,
          includeCheckpoint: true,
          cpRunOverride: { conclusion: 'success' },
        })
      )
    ).rejects.toThrow(/conclusion in \[failure, timed_out, cancelled\]/);
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          jobsOverride: preOciJobs,
          artifactsOverride: preOciArtifacts,
          includeCheckpoint: true,
          cpArtifactsOverride: [
            { id: 2001, name: `embedded-recovery-checkpoint-${releaseTag}-attempt-1`, size_in_bytes: 9000, created_at: '2026-12-10T11:05:00Z' },
            { id: 2002, name: `embedded-recovery-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T11:05:30Z' },
          ],
        })
      )
    ).rejects.toThrow(/missing required artifact "embedded-recovery-oci-full-v2\.0\.0-beta\.5-attempt-1"/);

    // T06 / F03: Stale artifact outside producing job window / predating attempt 2 MUST fail closed!
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          runOverride: { run_attempt: 2, run_started_at: '2026-12-10T12:00:00Z' },
          artifactsOverride: [
            { id: 1001, name: `release-assets-${releaseTag}-attempt-2`, size_in_bytes: 50000, created_at: '2026-12-10T12:05:00Z' },
            { id: 1002, name: `embedded-candidate-${releaseTag}-attempt-2`, size_in_bytes: 8000, created_at: '2026-12-10T10:06:00Z' },
          ],
        })
      )
    ).rejects.toThrow(/outside producing job.*refusing stale or mismatched cross-attempt artifact/);

    // Duplicate artifact names within an attempt MUST fail closed!
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          artifactsOverride: [
            { id: 1001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
            { id: 1002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:06:00Z' },
            { id: 1099, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:07:00Z' },
          ],
        })
      )
    ).rejects.toThrow(/duplicate\/multi-attempt artifact name collision/);

    // Missing run_started_at on run_attempt > 1 MUST fail closed!
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          runOverride: { run_attempt: 2, run_started_at: '' },
        })
      )
    ).rejects.toThrow(/run_attempt=2 without run_started_at/);

    // Clean run_attempt=2 where all jobs match attempt 2 and all -attempt-2 artifacts fall within attempt 2 job windows succeeds!
    const cleanAttempt2 = await verifyV2RecoverySource(
      makeFixture({
        runOverride: { run_attempt: 2, run_started_at: '2026-12-10T12:00:00Z' },
        artifactsOverride: [
          { id: 1001, name: `release-assets-${releaseTag}-attempt-2`, size_in_bytes: 50000, created_at: '2026-12-10T12:05:00Z' },
          { id: 1002, name: `embedded-candidate-${releaseTag}-attempt-2`, size_in_bytes: 8000, created_at: '2026-12-10T12:06:00Z' },
        ],
      })
    );
    expect(cleanAttempt2.failed_run_attempt).toBe(2);
    expect(cleanAttempt2.release_assets_artifact_name).toBe(`release-assets-${releaseTag}-attempt-2`);
    expect(cleanAttempt2.embedded_candidate_artifact_name).toBe(`embedded-candidate-${releaseTag}-attempt-2`);

    // Missing / non-numeric failed_run_id, non-failed run, wrong SHA, wrong workflow/event/branch, expired artifact -> REJECT
    await expect(
      verifyV2RecoverySource({ ...makeFixture(), failedRunId: '' })
    ).rejects.toThrow(/failed_run_id must be a positive decimal integer/);
    await expect(
      verifyV2RecoverySource(makeFixture({ runOverride: { conclusion: 'success' } }))
    ).rejects.toThrow(/conclusion in \[failure, timed_out, cancelled\]/);
    await expect(
      verifyV2RecoverySource(makeFixture({ runOverride: { head_sha: 'b'.repeat(40) } }))
    ).rejects.toThrow(/head_sha.*does not match/);
    await expect(
      verifyV2RecoverySource(makeFixture({ runOverride: { path: '.github/workflows/pr-check.yml' } }))
    ).rejects.toThrow(/\.github\/workflows\/release\.yml/);
    await expect(
      verifyV2RecoverySource(makeFixture({ runOverride: { event: 'workflow_dispatch' } }))
    ).rejects.toThrow(/triggered by tag push/);
    await expect(
      verifyV2RecoverySource(makeFixture({ runOverride: { head_branch: 'v2.0.0-beta.4' } }))
    ).rejects.toThrow(/head_branch.*does not match/);
    await expect(
      verifyV2RecoverySource(makeFixture({ workflowOverride: { state: 'disabled_manually' } }))
    ).rejects.toThrow(/not the active Build and Release workflow/);
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          jobsOverride: [
            { name: 'Release preflight', status: 'completed', conclusion: 'success' },
            { name: 'Build release assets', status: 'completed', conclusion: 'failure' },
          ],
        })
      )
    ).rejects.toThrow(/Build release assets must have succeeded/);
    await expect(
      verifyV2RecoverySource(makeFixture({ artifactDetailOverride: { 1002: { expired: true } } }))
    ).rejects.toThrow(/failed provenance verification/);
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          artifactDetailOverride: {
            1001: { workflow_run: { id: Number(failedRunId), head_sha: 'c'.repeat(40) } },
          },
        })
      )
    ).rejects.toThrow(/failed provenance verification/);

    // T07 / F05: Missing embedded-candidate after Docker succeeded cites minimum recovery contract explicitly.
    await expect(
      verifyV2RecoverySource(
        makeFixture({
          artifactsOverride: [
            { id: 1001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
          ],
        })
      )
    ).rejects.toThrow(/Minimum v2 Beta recovery contract/);

    // T07 / F05: Historical pre-MWN (Linux-only), single-arch slot, pre-slot, and ephemeral-key release-assets fail closed with explicit minimum recovery contract diagnostics!
    const completeAssets = [
      'management.html',
      'release-notes.md',
      `cpamp-slot_${releaseTag}_linux_amd64.tar.gz`,
      `cpamp-slot_${releaseTag}_linux_arm64.tar.gz`,
      `native/cpamp-native-v2_${releaseTag}_linux_amd64.tar.gz`,
      `native/cpamp-native-v2_${releaseTag}_linux_arm64.tar.gz`,
      `native/cpamp-native-v2_${releaseTag}_darwin_amd64.tar.gz`,
      `native/cpamp-native-v2_${releaseTag}_darwin_arm64.tar.gz`,
      `native/cpamp-native-v2_${releaseTag}_windows_amd64.zip`,
      `native/cpamp-native-v2_${releaseTag}_windows_arm64.zip`,
    ];
    expect(verifyV2ReleaseAssetsLayout(completeAssets, releaseTag).native_archives).toHaveLength(6);
    expect(() =>
      verifyV2ReleaseAssetsLayout(
        completeAssets.filter((f) => !f.includes('darwin') && !f.includes('windows')),
        releaseTag
      )
    ).toThrow(/missing 4\/6 MWN 6-platform native archive.*Minimum v2 Beta recovery contract/);
    expect(() =>
      verifyV2ReleaseAssetsLayout(
        completeAssets.filter((f) => !f.includes('cpamp-slot_v2.0.0-beta.5_linux_arm64')),
        releaseTag
      )
    ).toThrow(/missing 1\/2 dual-arch slot archive.*Minimum v2 Beta recovery contract/);
    expect(() =>
      verifyV2ReleaseAssetsLayout([...completeAssets, 'ephemeral-slot-signing-key.pub.json'], releaseTag)
    ).toThrow(/ephemeral slot signing key.*production-signed slot/);
    expect(MINIMUM_V2_RECOVERY_CONTRACT).toContain('6-platform MWN native');
    expect(MINIMUM_V2_RECOVERY_CONTRACT).toContain('dual-arch production-signed slot');
    expect(MINIMUM_V2_RECOVERY_CONTRACT).toContain('OCI layout archive');

    // T01 / F01: Checkpoint directory verification validates all cryptographic bindings and rejects any tampered field.
    const cpDir = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-checkpoint-verify-'));
    try {
      const sha256Of = (buf) => 'sha256:' + createHash('sha256').update(buf).digest('hex');
      const slimTar = Buffer.from('verified-slim-oci-tar-bytes');
      const fullTar = Buffer.from('verified-full-oci-tar-bytes');
      const composeText = 'services:\n  cpamp:\n    image: seakee/cpamp:2.0.0-beta.5-full\n';
      const composeSha = sha256Of(Buffer.from(composeText));
      const slimDigest = 'sha256:' + '1'.repeat(64);
      const fullDigest = 'sha256:' + '2'.repeat(64);
      const pairing = {
        schema_version: 2,
        version: releaseTag,
        source_commit: releaseSha,
        platforms: ['linux/amd64', 'linux/arm64'],
        compose: {
          filename: 'docker-compose.v2-embedded.yml',
          sha256: composeSha,
          size: Buffer.byteLength(composeText),
        },
        cpa: {
          version: '8.1.29',
          artifacts: {
            'linux/amd64': { artifact_id: 'sha256:' + '3'.repeat(64) },
            'linux/arm64': { artifact_id: 'sha256:' + '4'.repeat(64) },
          },
        },
        fullweb: { manifest_sha256: 'sha256:' + '3'.repeat(64) },
        api_contract: { sha256: 'sha256:' + '4'.repeat(64) },
        images: {
          slim: {
            repository: 'seakee/cpamp',
            tag: '2.0.0-beta.5',
            manifest_digest: slimDigest,
            image_ref: `seakee/cpamp:2.0.0-beta.5@${slimDigest}`,
            platforms: {
              'linux/amd64': {
                manifest_digest: 'sha256:' + '5'.repeat(64),
                image_config_digest: 'sha256:' + '6'.repeat(64),
                release_provenance_sha256: 'sha256:' + '7'.repeat(64),
              },
              'linux/arm64': {
                manifest_digest: 'sha256:' + '8'.repeat(64),
                image_config_digest: 'sha256:' + '9'.repeat(64),
                release_provenance_sha256: 'sha256:' + 'a'.repeat(64),
              },
            },
          },
          full: {
            repository: 'seakee/cpamp',
            tag: '2.0.0-beta.5-full',
            manifest_digest: fullDigest,
            image_ref: `seakee/cpamp:2.0.0-beta.5-full@${fullDigest}`,
            platforms: {
              'linux/amd64': {
                manifest_digest: 'sha256:' + 'b'.repeat(64),
                image_config_digest: 'sha256:' + 'c'.repeat(64),
                release_provenance_sha256: 'sha256:' + 'd'.repeat(64),
              },
              'linux/arm64': {
                manifest_digest: 'sha256:' + 'e'.repeat(64),
                image_config_digest: 'sha256:' + 'f'.repeat(64),
                release_provenance_sha256: 'sha256:' + '0'.repeat(64),
              },
            },
          },
        },
      };
      const pairingRaw = JSON.stringify(pairing, null, 2);
      const evidence = {
        schemaVersion: 2,
        sourceCommitClaim: releaseSha,
        images: {
          slim: {
            archive: 'slim.oci.tar',
            archiveSHA256: sha256Of(slimTar),
            archiveSize: slimTar.length,
            manifestDigest: slimDigest,
          },
          full: {
            archive: 'full.oci.tar',
            archiveSHA256: sha256Of(fullTar),
            archiveSize: fullTar.length,
            manifestDigest: fullDigest,
          },
        },
      };
      const baseAssetsArtifactId = '1001';
      const baseAssetsArtifactName = `release-assets-${releaseTag}-attempt-1`;
      const checkpoint = {
        schema_version: 2,
        original_failed_run_id: failedRunId,
        original_failed_run_attempt: 1,
        original_release_assets_artifact_id: baseAssetsArtifactId,
        original_release_assets_artifact_name: baseAssetsArtifactName,
        original_release_assets_producer_attempt: 1,
        recovery_run_id: checkpointRunId,
        recovery_run_attempt: 2,
        release_tag: releaseTag,
        release_sha: releaseSha,
        slim_digest: slimDigest,
        full_digest: fullDigest,
        pairing_sha256: sha256Of(Buffer.from(pairingRaw)),
        compose_sha256: composeSha,
        slim_oci_tar_sha256: sha256Of(slimTar),
        full_oci_tar_sha256: sha256Of(fullTar),
        slim_oci_tar_size: slimTar.length,
        full_oci_tar_size: fullTar.length,
      };
      writeFileSync(path.join(cpDir, 'recovery-checkpoint.json'), JSON.stringify(checkpoint, null, 2));
      writeFileSync(path.join(cpDir, 'embedded-release-pairing.json'), pairingRaw);
      writeFileSync(path.join(cpDir, 'docker-compose.v2-embedded.yml'), composeText);
      writeFileSync(path.join(cpDir, 'candidate-evidence.json'), JSON.stringify(evidence, null, 2));
      writeFileSync(path.join(cpDir, 'slim.oci.tar'), slimTar);
      writeFileSync(path.join(cpDir, 'full.oci.tar'), fullTar);

      // F11 positive #1: direct same-source checkpoint (failed_run_attempt == producer_attempt == 1)
      const verifiedCp = await verifyV2RecoveryCheckpoint({
        checkpointDir: cpDir,
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: 1,
        releaseAssetsArtifactId: baseAssetsArtifactId,
        releaseAssetsArtifactName: baseAssetsArtifactName,
        releaseAssetsProducerAttempt: 1,
        recoveryCheckpointRunId: checkpointRunId,
        checkpointRunAttempt: 2,
        requireOciArchives: true,
      });
      expect(verifiedCp.slim_digest).toBe(slimDigest);
      expect(verifiedCp.full_digest).toBe(fullDigest);
      const verifiedFull = await verifyV2OciArchiveAgainstEvidence({
        ociPath: path.join(cpDir, 'full.oci.tar'),
        role: 'full',
        evidence,
        pairing,
      });
      expect(verifiedFull.archive_size).toBe(fullTar.length);
      // Verify CLI modes (--verify-checkpoint-dir with all F11 bindings, --verify-oci-archive, --verify-release-assets-dir)
      const cpCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-checkpoint-dir',
          cpDir,
          '--tag',
          releaseTag,
          '--sha',
          releaseSha,
          '--failed-run-id',
          failedRunId,
          '--expected-failed-run-attempt',
          '1',
          '--expected-release-assets-artifact-id',
          baseAssetsArtifactId,
          '--expected-release-assets-artifact-name',
          baseAssetsArtifactName,
          '--expected-release-assets-producer-attempt',
          '1',
          '--recovery-checkpoint-run-id',
          checkpointRunId,
          '--checkpoint-run-attempt',
          '2',
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(cpCli.status, cpCli.stderr).toBe(0);

      // F11 positive #2: reused-attempt checkpoint (failed_run_attempt == 2, producer_attempt == 1)
      const reusedAttemptCheckpoint = {
        ...checkpoint,
        original_failed_run_attempt: 2,
        original_release_assets_producer_attempt: 1,
      };
      writeFileSync(
        path.join(cpDir, 'recovery-checkpoint.json'),
        JSON.stringify(reusedAttemptCheckpoint, null, 2)
      );
      const verifiedReusedCp = await verifyV2RecoveryCheckpoint({
        checkpointDir: cpDir,
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: 2,
        releaseAssetsArtifactId: baseAssetsArtifactId,
        releaseAssetsArtifactName: baseAssetsArtifactName,
        releaseAssetsProducerAttempt: 1,
        recoveryCheckpointRunId: checkpointRunId,
        checkpointRunAttempt: 2,
        requireOciArchives: true,
      });
      expect(verifiedReusedCp.checkpoint.original_failed_run_attempt).toBe(2);
      expect(verifiedReusedCp.checkpoint.original_release_assets_producer_attempt).toBe(1);
      const reusedCpCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-checkpoint-dir',
          cpDir,
          '--skip-oci-archives',
          '--tag',
          releaseTag,
          '--sha',
          releaseSha,
          '--failed-run-id',
          failedRunId,
          '--expected-failed-run-attempt',
          '2',
          '--expected-release-assets-artifact-id',
          baseAssetsArtifactId,
          '--expected-release-assets-artifact-name',
          baseAssetsArtifactName,
          '--expected-release-assets-producer-attempt',
          '1',
          '--recovery-checkpoint-run-id',
          checkpointRunId,
          '--checkpoint-run-attempt',
          '2',
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(reusedCpCli.status, reusedCpCli.stderr).toBe(0);

      // Restore direct attempt-1 checkpoint for subsequent negative checks.
      writeFileSync(path.join(cpDir, 'recovery-checkpoint.json'), JSON.stringify(checkpoint, null, 2));

      const ociCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-oci-archive',
          path.join(cpDir, 'full.oci.tar'),
          '--role',
          'full',
          '--evidence',
          path.join(cpDir, 'candidate-evidence.json'),
          '--pairing',
          path.join(cpDir, 'embedded-release-pairing.json'),
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(ociCli.status, ociCli.stderr).toBe(0);
      const assetsDir = path.join(cpDir, 'release-assets');
      mkdirSync(path.join(assetsDir, 'native'), { recursive: true });
      for (const rel of completeAssets) {
        writeFileSync(path.join(assetsDir, rel), 'fixture');
      }
      const assetsCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-release-assets-dir',
          assetsDir,
          '--tag',
          releaseTag,
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(assetsCli.status, assetsCli.stderr).toBe(0);
      rmSync(path.join(assetsDir, `native/cpamp-native-v2_${releaseTag}_windows_arm64.zip`));
      const missingMwnCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-release-assets-dir',
          assetsDir,
          '--tag',
          releaseTag,
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(missingMwnCli.status).not.toBe(0);
      expect(missingMwnCli.stderr).toContain('MWN 6-platform native archive');
      expect(missingMwnCli.stderr).toContain('Minimum v2 Beta recovery contract');

      // F11 negatives: same original_failed_run_id with mismatched attempt / artifact_id / artifact_name / producer_attempt / legacy schema v1 -> FAIL CLOSED!
      const validCheckpointExpectations = {
        checkpointDir: cpDir,
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: 1,
        releaseAssetsArtifactId: baseAssetsArtifactId,
        releaseAssetsArtifactName: baseAssetsArtifactName,
        releaseAssetsProducerAttempt: 1,
        recoveryCheckpointRunId: checkpointRunId,
        checkpointRunAttempt: 2,
      };
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          failedRunAttempt: 2,
        })
      ).rejects.toThrow(/original_failed_run_attempt.*does not match/);
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          releaseAssetsArtifactId: '9999',
        })
      ).rejects.toThrow(/original_release_assets_artifact_id.*does not match/);
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          failedRunAttempt: 2,
          releaseAssetsArtifactName: `release-assets-${releaseTag}-attempt-2`,
          releaseAssetsProducerAttempt: 2,
        })
      ).rejects.toThrow(/original_failed_run_attempt.*does not match/);
      expect(() =>
        verifyV2RecoveryCheckpointRecord(
          {
            ...checkpoint,
            original_failed_run_attempt: 2,
            original_release_assets_producer_attempt: 2,
            original_release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
          },
          {
            ...validCheckpointExpectations,
            failedRunAttempt: 2,
            releaseAssetsProducerAttempt: 2,
            releaseAssetsArtifactName: `release-assets-${releaseTag}-attempt-2`,
          }
        )
      ).toThrow(/original_release_assets_artifact_name.*does not match/);
      expect(() =>
        verifyV2RecoveryCheckpointRecord(
          {
            ...checkpoint,
            original_failed_run_attempt: 2,
            original_release_assets_producer_attempt: 1,
          },
          {
            ...validCheckpointExpectations,
            failedRunAttempt: 2,
            releaseAssetsProducerAttempt: 2,
            releaseAssetsArtifactName: `release-assets-${releaseTag}-attempt-2`,
          }
        )
      ).toThrow(/original_release_assets_producer_attempt.*does not match/);
      expect(() =>
        verifyV2RecoveryCheckpointRecord(
          {
            ...checkpoint,
            schema_version: 1,
          },
          validCheckpointExpectations
        )
      ).toThrow(/Incompatible recovery-checkpoint\.json schema_version: 1/);
      const mismatchedAttemptCli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-checkpoint-dir',
          cpDir,
          '--skip-oci-archives',
          '--tag',
          releaseTag,
          '--sha',
          releaseSha,
          '--failed-run-id',
          failedRunId,
          '--expected-failed-run-attempt',
          '2',
          '--expected-release-assets-artifact-id',
          baseAssetsArtifactId,
          '--expected-release-assets-artifact-name',
          baseAssetsArtifactName,
          '--expected-release-assets-producer-attempt',
          '1',
          '--recovery-checkpoint-run-id',
          checkpointRunId,
          '--checkpoint-run-attempt',
          '2',
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(mismatchedAttemptCli.status).not.toBe(0);
      expect(mismatchedAttemptCli.stderr).toContain('original_failed_run_attempt');

      writeFileSync(
        path.join(cpDir, 'recovery-checkpoint.json'),
        JSON.stringify({ ...checkpoint, schema_version: 1 }, null, 2)
      );
      const legacySchemaV1Cli = spawnSync(
        process.execPath,
        [
          'bin/release/verify-v2-recovery-source.mjs',
          '--verify-checkpoint-dir',
          cpDir,
          '--skip-oci-archives',
          '--tag',
          releaseTag,
          '--sha',
          releaseSha,
          '--failed-run-id',
          failedRunId,
          '--expected-failed-run-attempt',
          '1',
          '--expected-release-assets-artifact-id',
          baseAssetsArtifactId,
          '--expected-release-assets-artifact-name',
          baseAssetsArtifactName,
          '--expected-release-assets-producer-attempt',
          '1',
          '--recovery-checkpoint-run-id',
          checkpointRunId,
          '--checkpoint-run-attempt',
          '2',
        ],
        { cwd: repoRoot, encoding: 'utf8' }
      );
      expect(legacySchemaV1Cli.status).not.toBe(0);
      expect(legacySchemaV1Cli.stderr).toContain('Incompatible recovery-checkpoint.json schema_version: 1');
      writeFileSync(path.join(cpDir, 'recovery-checkpoint.json'), JSON.stringify(checkpoint, null, 2));
      // Reject wrong original_failed_run_id or wrong checkpointRunAttempt
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          failedRunId: '111111111',
        })
      ).rejects.toThrow(/original_failed_run_id.*does not match/);
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          checkpointRunAttempt: 3,
        })
      ).rejects.toThrow(/recovery_run_attempt.*does not match/);

      // Reject altered full.oci.tar bytes
      writeFileSync(path.join(cpDir, 'full.oci.tar'), Buffer.from('corrupted-full-oci-tar-bytes'));
      await expect(
        verifyV2RecoveryCheckpoint({
          ...validCheckpointExpectations,
          requireOciArchives: true,
        })
      ).rejects.toThrow(/SHA-256 mismatch/);
    } finally {
      rmSync(cpDir, { recursive: true, force: true });
    }
  });

  it('enforces v2 recovery source provenance for RC and Stable: accepts tagged source runs, rejects v2/main head_branch, and rejects non-canonical alpha (GA-02)', async () => {
    const { verifyV2RecoverySource } = await import('../bin/release/verify-v2-recovery-source.mjs');
    const repo = 'cpamp-hq/cpamp';
    const sha = 'a'.repeat(40);
    const failedRunId = '987654321';

    const makeFixture = ({ headBranch, runTag = 'v2.0.0-rc.1' } = {}) => {
      const run = {
        id: Number(failedRunId),
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        event: 'push',
        status: 'completed',
        conclusion: 'failure',
        head_sha: sha,
        head_branch: headBranch,
        run_attempt: 1,
        run_started_at: '2026-12-10T10:00:00Z',
        workflow_id: 42,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const fetchImpl = async (url) => {
        const ok = (body) => new Response(JSON.stringify(body), { status: 200 });
        if (url.endsWith(`/actions/runs/${failedRunId}`)) return ok(run);
        if (url.endsWith(`/actions/runs/${failedRunId}/attempts/1`)) return ok(run);
        if (url.endsWith('/actions/workflows/42')) {
          return ok({
            id: 42,
            path: '.github/workflows/release.yml',
            name: 'Build and Release',
            state: 'active',
          });
        }
        if (url.includes(`/actions/runs/${failedRunId}/attempts/1/jobs`)) return ok({ jobs: [] });
        if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) return ok({ artifacts: [] });
        return new Response('{}', { status: 404 });
      };
      return verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag: runTag,
        releaseSha: sha,
        failedRunId,
        fetchImpl,
      });
    };

    // Tag-push RC and Stable source runs carry the exact tag as head_branch and
    // clear the policy/branch gate; empty fixtures then fail closed at job provenance.
    for (const runTag of ['v2.0.0-rc.1', 'v2.0.0']) {
      const taggedErr = await makeFixture({ headBranch: runTag, runTag }).then(
        () => null,
        (error) => error.message
      );
      expect(taggedErr).not.toBeNull();
      expect(taggedErr).not.toMatch(/head_branch/);
      expect(taggedErr).toMatch(
        /no jobs recorded for attempt 1|Release preflight must have succeeded|Build release assets must have succeeded/
      );

      // A v2-headed or main-headed source run is rejected at the head_branch gate.
      for (const headBranch of ['v2', 'main']) {
        await expect(makeFixture({ headBranch, runTag })).rejects.toThrow(
          `Failed source run head_branch (${headBranch}) does not match ${runTag}`
        );
      }
    }

    // Non-canonical v2 alpha tags remain rejected before any network IO.
    await expect(
      makeFixture({ headBranch: 'v2.0.0-alpha.1', runTag: 'v2.0.0-alpha.1' })
    ).rejects.toThrow(/Expected a canonical v2 release tag/);

    // Recoverable v2 Stable failures in Reconcile v2 Stable image aliases or Promote v2 Stable GitHub Latest
    // are accepted by verifyV2RecoverySource, and a v2-headed checkpoint run is rejected (must be main).
    const makeFullStableRun = ({ failedJobName, checkpointHeadBranch = null }) => {
      const dockerFailed = failedJobName === 'Build and publish Docker images';
      const baseJobs = dockerFailed
        ? [
            { id: 1, run_attempt: 1, name: 'Release preflight', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:00:00Z', completed_at: '2026-12-22T10:01:00Z' },
            { id: 2, run_attempt: 1, name: 'Build release assets', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:01:05Z', completed_at: '2026-12-22T10:05:00Z' },
            { id: 3, run_attempt: 1, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:05:05Z', completed_at: '2026-12-22T10:05:30Z' },
            { id: 4, run_attempt: 1, name: 'Build and publish Docker images', status: 'completed', conclusion: 'failure', started_at: '2026-12-22T10:05:35Z', completed_at: '2026-12-22T10:10:00Z' },
            { id: 5, run_attempt: 1, name: 'Package v2 release assets', status: 'completed', conclusion: 'skipped', started_at: '2026-12-22T10:10:05Z', completed_at: '2026-12-22T10:10:06Z' },
          ]
        : [
            { id: 1, run_attempt: 1, name: 'Release preflight', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:00:00Z', completed_at: '2026-12-22T10:01:00Z' },
            { id: 2, run_attempt: 1, name: 'Build release assets', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:01:05Z', completed_at: '2026-12-22T10:05:00Z' },
            { id: 3, run_attempt: 1, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:05:05Z', completed_at: '2026-12-22T10:05:30Z' },
            { id: 4, run_attempt: 1, name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:05:35Z', completed_at: '2026-12-22T10:10:00Z' },
            { id: 5, run_attempt: 1, name: 'Package v2 release assets', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:10:05Z', completed_at: '2026-12-22T10:12:00Z' },
            { id: 6, run_attempt: 1, name: 'Publish GitHub Release', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:12:05Z', completed_at: '2026-12-22T10:12:30Z' },
            { id: 7, run_attempt: 1, name: 'publish_update_index / publish', status: 'completed', conclusion: 'success', started_at: '2026-12-22T10:12:35Z', completed_at: '2026-12-22T10:13:00Z' },
            {
              id: 8,
              run_attempt: 1,
              name: 'Reconcile v2 Stable image aliases',
              status: 'completed',
              conclusion: failedJobName === 'Reconcile v2 Stable image aliases' ? 'failure' : 'success',
              started_at: '2026-12-22T10:13:05Z',
              completed_at: '2026-12-22T10:14:00Z',
            },
            {
              id: 9,
              run_attempt: 1,
              name: 'Promote v2 Stable GitHub Latest',
              status: 'completed',
              conclusion:
                failedJobName === 'Promote v2 Stable GitHub Latest'
                  ? 'failure'
                  : failedJobName === 'Reconcile v2 Stable image aliases'
                    ? 'skipped'
                    : 'success',
              started_at: '2026-12-22T10:14:05Z',
              completed_at: '2026-12-22T10:14:30Z',
            },
          ];
      const run = {
        id: Number(failedRunId),
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        event: 'push',
        status: 'completed',
        conclusion: 'failure',
        head_sha: sha,
        head_branch: 'v2.0.0',
        run_attempt: 1,
        run_started_at: '2026-12-22T10:00:00Z',
        workflow_id: 42,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const cpRunId = '555444333';
      const cpRun = {
        id: Number(cpRunId),
        path: '.github/workflows/release-publish-recovery.yml',
        name: 'Recover Release Publication',
        event: 'workflow_dispatch',
        status: 'completed',
        conclusion: 'failure',
        head_sha: 'b'.repeat(40),
        head_branch: checkpointHeadBranch || 'main',
        run_attempt: 1,
        run_started_at: '2026-12-22T10:20:00Z',
        workflow_id: 43,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const fetchImpl = async (url) => {
        const ok = (body) => new Response(JSON.stringify(body), { status: 200 });
        if (url.endsWith(`/actions/runs/${failedRunId}`)) return ok(run);
        if (url.endsWith(`/actions/runs/${failedRunId}/attempts/1`)) return ok(run);
        if (url.endsWith('/actions/workflows/42')) {
          return ok({ id: 42, path: '.github/workflows/release.yml', name: 'Build and Release', state: 'active' });
        }
        if (url.includes(`/actions/runs/${failedRunId}/attempts/1/jobs`)) return ok({ jobs: baseJobs });
        const artifacts = dockerFailed
          ? [
              { id: 7001, name: 'release-assets-v2.0.0-attempt-1', expired: false, size_in_bytes: 50000, created_at: '2026-12-22T10:04:30Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
            ]
          : [
              { id: 7001, name: 'release-assets-v2.0.0-attempt-1', expired: false, size_in_bytes: 50000, created_at: '2026-12-22T10:04:30Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
              { id: 7002, name: 'embedded-candidate-v2.0.0-attempt-1', expired: false, size_in_bytes: 8000, created_at: '2026-12-22T10:09:30Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
              { id: 7003, name: 'embedded-oci-slim-v2.0.0-attempt-1', expired: false, size_in_bytes: 120000, created_at: '2026-12-22T10:09:35Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
              { id: 7004, name: 'embedded-oci-full-v2.0.0-attempt-1', expired: false, size_in_bytes: 140000, created_at: '2026-12-22T10:09:40Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
              { id: 7005, name: 'v2-release-bundle-v2.0.0-attempt-1', expired: false, size_in_bytes: 90000, created_at: '2026-12-22T10:11:30Z', workflow_run: { id: Number(failedRunId), head_sha: sha, head_branch: 'v2.0.0' } },
            ];
        if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) {
          return ok({ total_count: artifacts.length, artifacts });
        }
        const artifactMatch = url.match(/\/actions\/artifacts\/(\d+)$/);
        if (artifactMatch) {
          const found = artifacts.find((item) => item.id === Number(artifactMatch[1]));
          if (found) return ok(found);
        }
        if (url.endsWith(`/actions/runs/${cpRunId}`)) return ok(cpRun);
        if (url.endsWith(`/actions/runs/${cpRunId}/attempts/1`)) return ok(cpRun);
        if (url.endsWith('/actions/workflows/43')) {
          return ok({ id: 43, path: '.github/workflows/release-publish-recovery.yml', name: 'Recover Release Publication', state: 'active' });
        }
        return new Response('{}', { status: 404 });
      };
      return verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag: 'v2.0.0',
        releaseSha: sha,
        failedRunId,
        ...(checkpointHeadBranch ? { recoveryCheckpointRunId: cpRunId } : {}),
        fetchImpl,
      });
    };
    const aliasesFailed = await makeFullStableRun({ failedJobName: 'Reconcile v2 Stable image aliases' });
    expect(aliasesFailed.stable_aliases_job_conclusion).toBe('failure');
    expect(aliasesFailed.promote_latest_job_conclusion).toBe('skipped');
    const latestFailed = await makeFullStableRun({ failedJobName: 'Promote v2 Stable GitHub Latest' });
    expect(latestFailed.stable_aliases_job_conclusion).toBe('success');
    expect(latestFailed.promote_latest_job_conclusion).toBe('failure');
    await expect(
      makeFullStableRun({ failedJobName: 'Build and publish Docker images', checkpointHeadBranch: 'v2' })
    ).rejects.toThrow(/Checkpoint run head_branch \(v2\) must be main for v2 Stable recovery/);
  });

  it('enforces YAML-derived exact job identity matching for release, recovery, and reusable workflows (F06 / T04, T05)', async () => {
    const {
      RECOVERY_WORKFLOW_JOB_NAMES,
      RELEASE_WORKFLOW_JOB_NAMES,
      verifyV2RecoverySource,
    } = await import('../bin/release/verify-v2-recovery-source.mjs');

    const releaseYaml = parseYaml(readWorkflow('release.yml'));
    const recoveryYaml = parseYaml(readWorkflow('release-publish-recovery.yml'));
    const updateIndexYaml = parseYaml(readWorkflow('update-index-publish.yml'));

    const deriveWorkflowJobName = (workflow, jobId) => {
      const job = workflow.jobs[jobId];
      expect(job, `Missing job ${jobId}`).toBeTruthy();
      const callerLabel = job.name ?? jobId;
      if (job.uses === './.github/workflows/update-index-publish.yml') {
        const calleeEntries = Object.entries(updateIndexYaml.jobs ?? {});
        expect(calleeEntries).toHaveLength(1);
        const [calleeId, calleeJob] = calleeEntries[0];
        return `${callerLabel} / ${calleeJob.name ?? calleeId}`;
      }
      return callerLabel;
    };

    const derivedRelease = {
      preflight: deriveWorkflowJobName(releaseYaml, 'preflight'),
      buildAssets: deriveWorkflowJobName(releaseYaml, 'build_release_assets'),
      inspect: deriveWorkflowJobName(releaseYaml, 'inspect_github_release'),
      docker: deriveWorkflowJobName(releaseYaml, 'build_and_push_docker'),
      packageV2: deriveWorkflowJobName(releaseYaml, 'package_release_assets'),
      publish: deriveWorkflowJobName(releaseYaml, 'publish_github_release'),
      publishIndex: deriveWorkflowJobName(releaseYaml, 'publish_update_index'),
      reconcileAliases: deriveWorkflowJobName(releaseYaml, 'reconcile_v2_beta_aliases'),
      reconcileStableAliases: deriveWorkflowJobName(releaseYaml, 'reconcile_v2_stable_aliases'),
      promoteLatest: deriveWorkflowJobName(releaseYaml, 'promote_v2_github_latest'),
      notify: deriveWorkflowJobName(releaseYaml, 'notify_telegram'),
    };
    const derivedRecovery = {
      prepare: deriveWorkflowJobName(recoveryYaml, 'prepare_release'),
      recoverV2: deriveWorkflowJobName(recoveryYaml, 'recover_v2_beta_release'),
      publishIndex: deriveWorkflowJobName(recoveryYaml, 'publish_update_index'),
      reconcileAliases: deriveWorkflowJobName(recoveryYaml, 'reconcile_v2_beta_aliases'),
      reconcileStableAliases: deriveWorkflowJobName(recoveryYaml, 'reconcile_v2_stable_aliases'),
      promoteLatest: deriveWorkflowJobName(recoveryYaml, 'promote_v2_github_latest'),
      notify: deriveWorkflowJobName(recoveryYaml, 'notify_telegram'),
    };

    // Every actual YAML-derived job name MUST be in the exact matcher sets.
    for (const [slot, actualName] of Object.entries(derivedRelease)) {
      expect(RELEASE_WORKFLOW_JOB_NAMES[slot], `release.yml slot ${slot}`).toContain(actualName);
    }
    for (const [slot, actualName] of Object.entries(derivedRecovery)) {
      expect(RECOVERY_WORKFLOW_JOB_NAMES[slot], `release-publish-recovery.yml slot ${slot}`).toContain(actualName);
    }
    expect(derivedRelease.publishIndex).toBe('publish_update_index / publish');
    expect(derivedRelease.reconcileAliases).toBe('Reconcile v2 Beta image aliases');
    expect(derivedRelease.reconcileStableAliases).toBe('Reconcile v2 Stable image aliases');
    expect(derivedRelease.promoteLatest).toBe('Promote v2 Stable GitHub Latest');
    expect(derivedRecovery.publishIndex).toBe('publish_update_index / publish');
    expect(derivedRecovery.reconcileAliases).toBe('Reconcile v2 Beta image aliases');
    expect(derivedRecovery.reconcileStableAliases).toBe('Reconcile v2 Stable image aliases');
    expect(derivedRecovery.promoteLatest).toBe('Promote v2 Stable GitHub Latest');
    expect(derivedRecovery.notify).toBe('Optionally recover Telegram notification');
    const releaseTag = 'v2.0.0-beta.5';
    const releaseSha = 'a'.repeat(40);
    const dispatchV2Sha = 'd'.repeat(40);
    const failedRunId = '555000111';
    const cpRunId = '555000222';
    const repo = 'cpamp-hq/cpamp';

    const runScenario = async ({ releaseJobs, releaseArtifacts, includeCheckpoint = false, cpJobs = [], cpArtifacts = [] }) => {
      const run = {
        id: Number(failedRunId),
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        event: 'push',
        status: 'completed',
        conclusion: 'failure',
        head_sha: releaseSha,
        head_branch: releaseTag,
        run_attempt: 1,
        run_started_at: '2026-12-10T10:00:00Z',
        workflow_id: 42,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const cpRun = {
        id: Number(cpRunId),
        path: '.github/workflows/release-publish-recovery.yml',
        name: 'Recover Release Publication',
        event: 'workflow_dispatch',
        status: 'completed',
        conclusion: 'failure',
        head_sha: dispatchV2Sha,
        head_branch: 'v2',
        run_attempt: 1,
        run_started_at: '2026-12-10T11:00:00Z',
        workflow_id: 99,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const timedReleaseJobs = releaseJobs.map((j) => ({
        status: 'completed',
        run_attempt: 1,
        started_at: '2026-12-10T10:01:00Z',
        completed_at: '2026-12-10T10:15:00Z',
        ...j,
      }));
      const timedCpJobs = cpJobs.map((j) => ({
        status: 'completed',
        run_attempt: 1,
        started_at: '2026-12-10T11:01:00Z',
        completed_at: '2026-12-10T11:15:00Z',
        ...j,
      }));
      const fetchImpl = async (url) => {
        const ok = (body) => new Response(JSON.stringify(body), { status: 200 });
        if (url.endsWith(`/actions/runs/${failedRunId}`)) return ok(run);
        if (url.endsWith(`/actions/runs/${failedRunId}/attempts/1`)) return ok(run);
        if (url.endsWith('/actions/workflows/42')) {
          return ok({ id: 42, path: '.github/workflows/release.yml', name: 'Build and Release', state: 'active' });
        }
        if (url.includes(`/actions/runs/${failedRunId}/attempts/1/jobs`)) return ok({ jobs: timedReleaseJobs });
        if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) return ok({ artifacts: releaseArtifacts });
        if (url.endsWith(`/actions/runs/${cpRunId}`)) return ok(cpRun);
        if (url.endsWith(`/actions/runs/${cpRunId}/attempts/1`)) return ok(cpRun);
        if (url.endsWith('/actions/workflows/99')) {
          return ok({ id: 99, path: '.github/workflows/release-publish-recovery.yml', name: 'Recover Release Publication', state: 'active' });
        }
        if (url.includes(`/actions/runs/${cpRunId}/attempts/1/jobs`)) return ok({ jobs: timedCpJobs });
        if (url.includes(`/actions/runs/${cpRunId}/artifacts`)) return ok({ artifacts: cpArtifacts });
        const m = /\/actions\/artifacts\/(\d+)$/.exec(url);
        if (m) {
          const idNum = Number(m[1]);
          const a = releaseArtifacts.find((x) => x.id === idNum);
          if (a) return ok({ ...a, expired: false, updated_at: a.created_at, workflow_run: { id: Number(failedRunId), head_sha: releaseSha } });
          const c = cpArtifacts.find((x) => x.id === idNum);
          if (c) return ok({ ...c, expired: false, updated_at: c.created_at, workflow_run: { id: Number(cpRunId), head_sha: dispatchV2Sha } });
        }
        return new Response('{}', { status: 404 });
      };
      return verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag,
        releaseSha,
        failedRunId,
        ...(includeCheckpoint ? { recoveryCheckpointRunId: cpRunId } : {}),
        fetchImpl,
      });
    };

    const basePublishedReleaseJobs = [
      { name: derivedRelease.preflight, conclusion: 'success' },
      { name: derivedRelease.buildAssets, conclusion: 'success' },
      { name: derivedRelease.inspect, conclusion: 'success' },
      { name: derivedRelease.docker, conclusion: 'success' },
      { name: derivedRelease.packageV2, conclusion: 'success' },
      { name: derivedRelease.publish, conclusion: 'success' },
    ];
    const basePublishedReleaseArtifacts = [
      { id: 3001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
      { id: 3002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:06:00Z' },
      { id: 3003, name: `v2-release-bundle-${releaseTag}-attempt-1`, size_in_bytes: 60000, created_at: '2026-12-10T10:07:00Z' },
    ];

    // 1. T04: publish_update_index-only failure using exact YAML-derived reusable job name ("publish_update_index / publish")
    const indexOnly = await runScenario({
      releaseJobs: [
        ...basePublishedReleaseJobs,
        { name: derivedRelease.publishIndex, conclusion: 'failure' },
        { name: derivedRelease.reconcileAliases, conclusion: 'skipped' },
        { name: derivedRelease.notify, conclusion: 'skipped' },
      ],
      releaseArtifacts: basePublishedReleaseArtifacts,
    });
    expect(indexOnly.update_index_job_conclusion).toBe('failure');
    expect(indexOnly.aliases_job_conclusion).toBe('skipped');
    expect(indexOnly.allow_fresh_oci_build).toBe(false);

    // 1b. Representative named reusable workflow job name ("Publish v2 update-index-v2.json / Publish Update Channel Index")
    const namedReusableIndex = await runScenario({
      releaseJobs: [
        ...basePublishedReleaseJobs,
        { name: 'Publish v2 update-index-v2.json / Publish Update Channel Index', conclusion: 'failure' },
        { name: derivedRelease.reconcileAliases, conclusion: 'skipped' },
      ],
      releaseArtifacts: basePublishedReleaseArtifacts,
    });
    expect(namedReusableIndex.update_index_job_conclusion).toBe('failure');

    // 2. T05: Reconcile v2 Beta image aliases-only failure using exact YAML-derived name
    const aliasesOnly = await runScenario({
      releaseJobs: [
        ...basePublishedReleaseJobs,
        { name: derivedRelease.publishIndex, conclusion: 'success' },
        { name: derivedRelease.reconcileAliases, conclusion: 'failure' },
        { name: derivedRelease.notify, conclusion: 'skipped' },
      ],
      releaseArtifacts: basePublishedReleaseArtifacts,
    });
    expect(aliasesOnly.update_index_job_conclusion).toBe('success');
    expect(aliasesOnly.aliases_job_conclusion).toBe('failure');
    expect(aliasesOnly.allow_fresh_oci_build).toBe(false);

    // 3. Telegram-only failure in release.yml
    const telegramOnly = await runScenario({
      releaseJobs: [
        ...basePublishedReleaseJobs,
        { name: derivedRelease.publishIndex, conclusion: 'success' },
        { name: derivedRelease.reconcileAliases, conclusion: 'success' },
        { name: derivedRelease.notify, conclusion: 'failure' },
      ],
      releaseArtifacts: basePublishedReleaseArtifacts,
    });
    expect(telegramOnly.telegram_job_conclusion).toBe('failure');
    expect(telegramOnly.allow_fresh_oci_build).toBe(false);

    // 4. Recovery checkpoint downstream-only failures (index / aliases / Optionally recover Telegram notification)
    const preOciReleaseJobs = [
      { name: derivedRelease.preflight, conclusion: 'success' },
      { name: derivedRelease.buildAssets, conclusion: 'success' },
      { name: derivedRelease.inspect, conclusion: 'failure' },
      { name: derivedRelease.docker, conclusion: 'skipped' },
    ];
    const preOciReleaseArtifacts = [
      { id: 3001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:05:00Z' },
    ];
    const cpBaseArtifacts = [
      { id: 4001, name: `embedded-recovery-checkpoint-${releaseTag}-attempt-1`, size_in_bytes: 9000, created_at: '2026-12-10T11:05:00Z' },
      { id: 4002, name: `embedded-recovery-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T11:05:30Z' },
      { id: 4003, name: `embedded-recovery-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T11:06:00Z' },
    ];
    for (const [label, downstreamJobs, expectedKey] of [
      [
        'checkpoint index-only',
        [
          { name: derivedRecovery.publishIndex, conclusion: 'failure' },
          { name: derivedRecovery.reconcileAliases, conclusion: 'skipped' },
          { name: derivedRecovery.notify, conclusion: 'skipped' },
        ],
        'checkpoint_update_index_job_conclusion',
      ],
      [
        'checkpoint aliases-only',
        [
          { name: derivedRecovery.publishIndex, conclusion: 'success' },
          { name: derivedRecovery.reconcileAliases, conclusion: 'failure' },
          { name: derivedRecovery.notify, conclusion: 'skipped' },
        ],
        'checkpoint_aliases_job_conclusion',
      ],
      [
        'checkpoint telegram-only',
        [
          { name: derivedRecovery.publishIndex, conclusion: 'success' },
          { name: derivedRecovery.reconcileAliases, conclusion: 'success' },
          { name: derivedRecovery.notify, conclusion: 'failure' },
        ],
        'checkpoint_telegram_job_conclusion',
      ],
    ]) {
      const cpRes = await runScenario({
        releaseJobs: preOciReleaseJobs,
        releaseArtifacts: preOciReleaseArtifacts,
        includeCheckpoint: true,
        cpJobs: [
          { name: derivedRecovery.prepare, conclusion: 'success' },
          { name: derivedRecovery.recoverV2, conclusion: 'success' },
          ...downstreamJobs,
        ],
        cpArtifacts: cpBaseArtifacts,
      });
      expect(cpRes[expectedKey], label).toBe('failure');
      expect(cpRes.allow_fresh_oci_build, label).toBe(false);
    }

    // 5. Strict exact-set enforcement: reject mismatched legacy names, loose substrings, and duplicate aliases!
    for (const bogusName of [
      'Reconcile v2 Beta OCI aliases',
      'Reconcile v2 Beta image aliases (shadow)',
      'Publish v2 update-index-v2.json',
      'publish_update_index / publish / extra',
      'Notify Telegram extra',
    ]) {
      await expect(
        runScenario({
          releaseJobs: [...basePublishedReleaseJobs, { name: bogusName, conclusion: 'failure' }],
          releaseArtifacts: basePublishedReleaseArtifacts,
        })
      ).rejects.toThrow(/did not fail, time out, or get cancelled in an eligible post-build release\/publish job/);
    }
    // Recovery checkpoint MUST reject release.yml's "Notify Telegram" (recovery uses "Optionally recover Telegram notification").
    await expect(
      runScenario({
        releaseJobs: preOciReleaseJobs,
        releaseArtifacts: preOciReleaseArtifacts,
        includeCheckpoint: true,
        cpJobs: [
          { name: derivedRecovery.prepare, conclusion: 'success' },
          { name: derivedRecovery.recoverV2, conclusion: 'success' },
          { name: 'Notify Telegram', conclusion: 'failure' },
        ],
        cpArtifacts: cpBaseArtifacts,
      })
    ).rejects.toThrow(/did not fail, time out, or get cancelled in an eligible recovery or downstream publish job/);
    // Reject duplicate conflicting aliases for the same logical slot.
    await expect(
      runScenario({
        releaseJobs: [
          ...basePublishedReleaseJobs,
          { name: 'publish_update_index / publish', conclusion: 'failure' },
          { name: 'Publish v2 update-index-v2.json / Publish Update Channel Index', conclusion: 'failure' },
        ],
        releaseArtifacts: basePublishedReleaseArtifacts,
      })
    ).rejects.toThrow(/multiple conflicting jobs for publish_update_index/);
  });

  it('blocks unsafe rerun rebuilds after partial publish and recovers Attempt 1 via explicit failed_run_attempt=1 (F07)', async () => {
    const { verifyV2RecoverySource } = await import('../bin/release/verify-v2-recovery-source.mjs');
    const releaseYaml = parseYaml(readWorkflow('release.yml'));
    const guardStep = releaseYaml.jobs.build_and_push_docker.steps.find(
      (step) => step.name === 'Guard against unsafe v2 Beta candidate rebuild on rerun'
    );
    expect(guardStep).toBeTruthy();

    // Part A: Execute the exact release.yml pre-rebuild guard shell script with stubbed curl + skopeo!
    const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-f07-rerun-guard-'));
    try {
      const binDir = path.join(scratch, 'bin');
      const runnerTemp = path.join(scratch, 'runner-temp');
      mkdirSync(binDir, { recursive: true });
      mkdirSync(runnerTemp, { recursive: true });
      const curlStub = path.join(binDir, 'curl');
      const skopeoStub = path.join(binDir, 'skopeo');
      writeFileSync(
        curlStub,
        `#!/usr/bin/env bash
set -euo pipefail
out=""
write_code="false"
for ((i=1; i<=$#; i++)); do
  arg="\${!i}"
  if [ "\${arg}" = "--output" ]; then
    j=$((i + 1))
    out="\${!j}"
  elif [ "\${arg}" = "--write-out" ]; then
    write_code="true"
  fi
done
if [ -n "\${out}" ]; then
  printf '{"id": 1}\n' > "\${out}"
fi
if [ "\${write_code}" = "true" ]; then
  printf '%s' "\${STUB_RELEASE_HTTP_CODE:-404}"
fi
`,
        { mode: 0o755 }
      );
      writeFileSync(
        skopeoStub,
        `#!/usr/bin/env bash
set -euo pipefail
if [ "$1" = "inspect" ]; then
  target="\${*: -1}"
  if [ -n "\${STUB_EXISTING_TAG:-}" ] && [ "\${target}" = "\${STUB_EXISTING_TAG}" ]; then
    printf '{"Digest":"sha256:${'1'.repeat(64)}"}\n'
    exit 0
  fi
  echo "manifest unknown" >&2
  exit 1
fi
exit 0
`,
        { mode: 0o755 }
      );
      const runGuard = (extraEnv = {}) =>
        spawnSync('bash', ['-c', guardStep.run], {
          cwd: repoRoot,
          encoding: 'utf8',
          env: {
            ...process.env,
            PATH: `${binDir}:${process.env.PATH}`,
            RUNNER_TEMP: runnerTemp,
            RELEASE_TAG: 'v2.0.0-beta.5',
            VERSION_TAG: '2.0.0-beta.5',
            GITHUB_SHA: 'a'.repeat(40),
            GITHUB_API_URL: 'https://api.github.invalid',
            GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
            GITHUB_RUN_ID: '777111',
            RUN_ATTEMPT: '2',
            INSPECT_RELEASE_STATE: 'missing',
            INSPECT_RELEASE_ID: '',
            GITHUB_TOKEN: 'stub-token',
            GHCR_USERNAME: 'actor',
            GHCR_TOKEN: 'stub-token',
            DOCKERHUB_USERNAME: 'seakee',
            DOCKERHUB_TOKEN: 'stub-token',
            ...extraEnv,
          },
        });

      // Attempt 1 partially pushed GHCR slim -> Attempt 2 rerun guard MUST fail closed with explicit recovery hint!
      const blockedByPartialOci = runGuard({
        STUB_RELEASE_HTTP_CODE: '404',
        STUB_EXISTING_TAG: 'docker://ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5',
      });
      expect(blockedByPartialOci.status).not.toBe(0);
      expect(blockedByPartialOci.stderr).toContain('refusing unsafe native rerun candidate rebuild');
      expect(blockedByPartialOci.stderr).toContain('release-publish-recovery.yml');
      expect(blockedByPartialOci.stderr).toContain('failed_run_id=777111');
      expect(blockedByPartialOci.stderr).toContain('failed_run_attempt=1');

      // Draft GitHub Release already exists -> MUST fail closed immediately!
      const blockedByDraftRelease = runGuard({
        INSPECT_RELEASE_STATE: 'draft',
        INSPECT_RELEASE_ID: '888',
      });
      expect(blockedByDraftRelease.status).not.toBe(0);
      expect(blockedByDraftRelease.stderr).toContain('existing GitHub Release (state=draft, id=888)');

      // Published GitHub Release exists on live API -> MUST fail closed immediately!
      const blockedByPublishedRelease = runGuard({
        STUB_RELEASE_HTTP_CODE: '200',
      });
      expect(blockedByPublishedRelease.status).not.toBe(0);
      expect(blockedByPublishedRelease.stderr).toContain('published GitHub Release already exists');

      // Clean rerun when all 6 OCI tags and GitHub Release are absent -> guard passes!
      const allowedCleanRerun = runGuard({
        STUB_RELEASE_HTTP_CODE: '404',
        STUB_EXISTING_TAG: '',
      });
      expect(allowedCleanRerun.status, allowedCleanRerun.stderr).toBe(0);
    } finally {
      rmSync(scratch, { recursive: true, force: true });
    }

    // Part B: Recovery with failed_run_attempt=1 after Attempt 2 rerun was blocked selects ONLY Attempt 1's preserved immutable artifacts!
    const releaseTag = 'v2.0.0-beta.5';
    const releaseSha = 'a'.repeat(40);
    const failedRunId = '777111';
    const repo = 'cpamp-hq/cpamp';
    const attempt1Run = {
      id: Number(failedRunId),
      path: '.github/workflows/release.yml',
      name: 'Build and Release',
      event: 'push',
      status: 'completed',
      conclusion: 'failure',
      head_sha: releaseSha,
      head_branch: releaseTag,
      run_attempt: 1,
      run_started_at: '2026-12-10T10:00:00Z',
      workflow_id: 42,
      repository: { full_name: repo },
      head_repository: { full_name: repo },
    };
    const attempt2Run = {
      ...attempt1Run,
      run_attempt: 2,
      run_started_at: '2026-12-10T12:00:00Z',
    };
    const attempt1Jobs = [
      { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
      { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
      { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
      { name: 'Build and publish Docker images', status: 'completed', conclusion: 'failure', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
    ];
    const attempt2Jobs = [
      { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:01:00Z' },
      { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:01:05Z', completed_at: '2026-12-10T12:05:00Z' },
      { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:05:05Z', completed_at: '2026-12-10T12:05:30Z' },
      { name: 'Build and publish Docker images', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:05:35Z', completed_at: '2026-12-10T12:06:00Z' },
    ];
    const allArtifacts = [
      { id: 5001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, digest: `sha256:${'1'.repeat(64)}`, created_at: '2026-12-10T10:04:30Z' },
      { id: 5002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, digest: `sha256:${'2'.repeat(64)}`, created_at: '2026-12-10T10:08:00Z' },
      { id: 5003, name: `embedded-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, digest: `sha256:${'3'.repeat(64)}`, created_at: '2026-12-10T10:08:30Z' },
      { id: 5004, name: `embedded-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, digest: `sha256:${'4'.repeat(64)}`, created_at: '2026-12-10T10:09:00Z' },
      // Attempt 2 built release-assets-attempt-2 with overwrite:false before the pre-rebuild guard blocked docker!
      { id: 5005, name: `release-assets-${releaseTag}-attempt-2`, size_in_bytes: 50000, digest: `sha256:${'5'.repeat(64)}`, created_at: '2026-12-10T12:04:30Z' },
    ];
    const makeF07Fetch = ({ detailOverride = {}, artifactsOverride = allArtifacts } = {}) => async (url) => {
      const ok = (body) => new Response(JSON.stringify(body), { status: 200 });
      if (url.endsWith(`/actions/runs/${failedRunId}`)) return ok(attempt2Run);
      if (url.endsWith(`/actions/runs/${failedRunId}/attempts/1`)) return ok(attempt1Run);
      if (url.endsWith(`/actions/runs/${failedRunId}/attempts/2`)) return ok(attempt2Run);
      if (url.endsWith('/actions/workflows/42')) {
        return ok({ id: 42, path: '.github/workflows/release.yml', name: 'Build and Release', state: 'active' });
      }
      if (url.includes(`/actions/runs/${failedRunId}/attempts/1/jobs`)) return ok({ jobs: attempt1Jobs });
      if (url.includes(`/actions/runs/${failedRunId}/attempts/2/jobs`)) return ok({ jobs: attempt2Jobs });
      if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) return ok({ artifacts: artifactsOverride });
      const m = /\/actions\/artifacts\/(\d+)$/.exec(url);
      if (m) {
        const found = artifactsOverride.find((x) => x.id === Number(m[1]));
        if (found) {
          return ok({
            ...found,
            expired: false,
            updated_at: found.created_at,
            workflow_run: { id: Number(failedRunId), head_sha: releaseSha },
            ...(detailOverride[found.id] ?? {}),
          });
        }
      }
      return new Response('{}', { status: 404 });
    };

    const recoveredAttempt1 = await verifyV2RecoverySource({
      apiBase: 'https://api.github.invalid',
      repository: repo,
      token: 'fixture-token',
      releaseTag,
      releaseSha,
      failedRunId,
      failedRunAttempt: '1',
      fetchImpl: makeF07Fetch(),
    });
    expect(recoveredAttempt1).toMatchObject({
      failed_run_attempt: 1,
      release_assets_artifact_id: '5001',
      release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
      embedded_candidate_artifact_id: '5002',
      embedded_candidate_artifact_name: `embedded-candidate-${releaseTag}-attempt-1`,
      embedded_oci_slim_artifact_id: '5003',
      embedded_oci_slim_artifact_name: `embedded-oci-slim-${releaseTag}-attempt-1`,
      embedded_oci_full_artifact_id: '5004',
      embedded_oci_full_artifact_name: `embedded-oci-full-${releaseTag}-attempt-1`,
      has_embedded_oci_archives: true,
      allow_fresh_oci_build: false,
    });

    // Reject out-of-range failed_run_attempt (> latest run_attempt=2).
    await expect(
      verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: '3',
        fetchImpl: makeF07Fetch(),
      })
    ).rejects.toThrow(/Requested failed_run_attempt \(3\) exceeds latest run_attempt \(2\)/);

    // Reject conflicting list vs detail artifact digest.
    await expect(
      verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: '1',
        fetchImpl: makeF07Fetch({ detailOverride: { 5002: { digest: `sha256:${'f'.repeat(64)}` } } }),
      })
    ).rejects.toThrow(/conflicting digests between list/);

    // Reject identical digest between slim and full OCI artifacts.
    await expect(
      verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag,
        releaseSha,
        failedRunId,
        failedRunAttempt: '1',
        fetchImpl: makeF07Fetch({
          artifactsOverride: allArtifacts.map((item) =>
            item.id === 5004 ? { ...item, digest: `sha256:${'3'.repeat(64)}` } : item
          ),
        }),
      })
    ).rejects.toThrow(/conflicting identical artifact digests/);
  });

  it('enforces explicit timed_out/cancelled boundaries and Re-run failed jobs vs Re-run all jobs provenance (F08, F09)', async () => {
    const { verifyV2RecoverySource } = await import('../bin/release/verify-v2-recovery-source.mjs');
    const releaseTag = 'v2.0.0-beta.5';
    const releaseSha = 'a'.repeat(40);
    const dispatchV2Sha = 'd'.repeat(40);
    const failedRunId = '888000111';
    const cpRunId = '888000222';
    const repo = 'cpamp-hq/cpamp';

    const runCheck = async ({
      runAttempt = 1,
      latestRunAttempt = runAttempt,
      runConclusion = 'failure',
      runStartedAt = runAttempt === 1 ? '2026-12-10T10:00:00Z' : '2026-12-10T12:00:00Z',
      jobs,
      historicalAttempts = [],
      artifacts,
      failedRunAttempt = '',
      includeCheckpoint = false,
      cpAttempt = 1,
      cpConclusion = 'failure',
      cpStartedAt = cpAttempt === 1 ? '2026-12-10T11:00:00Z' : '2026-12-10T13:00:00Z',
      cpJobs = [],
      cpHistoricalAttempts = [],
      cpArtifacts = [],
      checkpointRunAttempt = '',
      checkpointRecord = null,
    }) => {
      const attemptRun = {
        id: Number(failedRunId),
        path: '.github/workflows/release.yml',
        name: 'Build and Release',
        event: 'push',
        status: 'completed',
        conclusion: runConclusion,
        head_sha: releaseSha,
        head_branch: releaseTag,
        run_attempt: runAttempt,
        run_started_at: runStartedAt,
        workflow_id: 42,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const latestRun = { ...attemptRun, run_attempt: latestRunAttempt };
      const cpRun = {
        id: Number(cpRunId),
        path: '.github/workflows/release-publish-recovery.yml',
        name: 'Recover Release Publication',
        event: 'workflow_dispatch',
        status: 'completed',
        conclusion: cpConclusion,
        head_sha: dispatchV2Sha,
        head_branch: 'v2',
        run_attempt: cpAttempt,
        run_started_at: cpStartedAt,
        workflow_id: 99,
        repository: { full_name: repo },
        head_repository: { full_name: repo },
      };
      const histByAttempt = new Map(historicalAttempts.map((h) => [h.attempt, h]));
      const cpHistByAttempt = new Map(cpHistoricalAttempts.map((h) => [h.attempt, h]));
      const fetchImpl = async (url) => {
        const ok = (body) => new Response(JSON.stringify(body), { status: 200 });
        if (url.endsWith(`/actions/runs/${failedRunId}`)) return ok(latestRun);
        if (url.endsWith(`/actions/runs/${failedRunId}/attempts/${runAttempt}`)) return ok(attemptRun);
        const histRunMatch = new RegExp(`/actions/runs/${failedRunId}/attempts/(\\d+)$`).exec(url);
        if (histRunMatch) {
          const hist = histByAttempt.get(Number(histRunMatch[1]));
          if (hist) {
            return ok({
              ...attemptRun,
              run_attempt: hist.attempt,
              run_started_at: hist.runStartedAt,
              conclusion: hist.conclusion ?? 'failure',
            });
          }
        }
        const histJobsMatch = new RegExp(`/actions/runs/${failedRunId}/attempts/(\\d+)/jobs`).exec(url);
        if (histJobsMatch) {
          const att = Number(histJobsMatch[1]);
          if (att === runAttempt) return ok({ jobs });
          const hist = histByAttempt.get(att);
          if (hist) return ok({ jobs: hist.jobs });
        }
        if (url.endsWith('/actions/workflows/42')) {
          return ok({ id: 42, path: '.github/workflows/release.yml', name: 'Build and Release', state: 'active' });
        }
        if (url.includes(`/actions/runs/${failedRunId}/artifacts`)) return ok({ artifacts });
        if (url.endsWith(`/actions/runs/${cpRunId}`)) return ok(cpRun);
        if (url.endsWith(`/actions/runs/${cpRunId}/attempts/${cpAttempt}`)) return ok(cpRun);
        const cpHistRunMatch = new RegExp(`/actions/runs/${cpRunId}/attempts/(\\d+)$`).exec(url);
        if (cpHistRunMatch) {
          const hist = cpHistByAttempt.get(Number(cpHistRunMatch[1]));
          if (hist) {
            return ok({
              ...cpRun,
              run_attempt: hist.attempt,
              run_started_at: hist.runStartedAt,
              conclusion: hist.conclusion ?? 'failure',
            });
          }
        }
        const cpHistJobsMatch = new RegExp(`/actions/runs/${cpRunId}/attempts/(\\d+)/jobs`).exec(url);
        if (cpHistJobsMatch) {
          const att = Number(cpHistJobsMatch[1]);
          if (att === cpAttempt) return ok({ jobs: cpJobs });
          const hist = cpHistByAttempt.get(att);
          if (hist) return ok({ jobs: hist.jobs });
        }
        if (url.endsWith('/actions/workflows/99')) {
          return ok({ id: 99, path: '.github/workflows/release-publish-recovery.yml', name: 'Recover Release Publication', state: 'active' });
        }
        if (url.includes(`/actions/runs/${cpRunId}/artifacts`)) return ok({ artifacts: cpArtifacts });
        const m = /\/actions\/artifacts\/(\d+)$/.exec(url);
        if (m) {
          const idNum = Number(m[1]);
          const a = artifacts.find((x) => x.id === idNum);
          if (a) return ok({ ...a, expired: false, updated_at: a.created_at, workflow_run: { id: Number(failedRunId), head_sha: releaseSha } });
          const c = cpArtifacts.find((x) => x.id === idNum);
          if (c) return ok({ ...c, expired: false, updated_at: c.created_at, workflow_run: { id: Number(cpRunId), head_sha: dispatchV2Sha } });
        }
        return new Response('{}', { status: 404 });
      };
      return verifyV2RecoverySource({
        apiBase: 'https://api.github.invalid',
        repository: repo,
        token: 'fixture-token',
        releaseTag,
        releaseSha,
        failedRunId,
        ...(failedRunAttempt ? { failedRunAttempt } : {}),
        ...(includeCheckpoint ? { recoveryCheckpointRunId: cpRunId } : {}),
        ...(checkpointRunAttempt ? { checkpointRunAttempt } : {}),
        ...(checkpointRecord ? { checkpointRecord } : {}),
        fetchImpl,
      });
    };

    // F08: timed_out & cancelled with complete durable evidence -> PASS!
    const completeTimedOut = await runCheck({
      runConclusion: 'timed_out',
      jobs: [
        { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
        { name: 'Build and publish Docker images', status: 'completed', conclusion: 'timed_out', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:25:00Z' },
      ],
      artifacts: [
        { id: 6001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
        { id: 6002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:15:00Z' },
        { id: 6003, name: `embedded-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T10:15:30Z' },
        { id: 6004, name: `embedded-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T10:16:00Z' },
      ],
    });
    expect(completeTimedOut.failed_run_conclusion).toBe('timed_out');
    expect(completeTimedOut.docker_job_conclusion).toBe('timed_out');
    expect(completeTimedOut.allow_fresh_oci_build).toBe(false);

    const completeCancelled = await runCheck({
      runConclusion: 'cancelled',
      jobs: [
        { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
        { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
        { name: 'Package v2 release assets', status: 'completed', conclusion: 'cancelled', run_attempt: 1, started_at: '2026-12-10T10:12:05Z', completed_at: '2026-12-10T10:13:00Z' },
      ],
      artifacts: [
        { id: 6001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
        { id: 6002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:08:00Z' },
      ],
    });
    expect(completeCancelled.failed_run_conclusion).toBe('cancelled');
    expect(completeCancelled.package_job_conclusion).toBe('cancelled');

    // F08: cancelled/timed_out recovery checkpoint with all 3 durable checkpoint artifacts -> PASS!
    for (const cpConclusion of ['timed_out', 'cancelled']) {
      const cpRes = await runCheck({
        runConclusion: 'failure',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'skipped', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:05:35Z' },
        ],
        artifacts: [
          { id: 6001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
        ],
        includeCheckpoint: true,
        cpConclusion,
        cpJobs: [
          { name: 'Validate and prepare GitHub Release', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T11:00:10Z', completed_at: '2026-12-10T11:01:00Z' },
          { name: 'Recover v2 Beta single-image, MWN native, and GitHub Prerelease', status: 'completed', conclusion: cpConclusion, run_attempt: 1, started_at: '2026-12-10T11:01:05Z', completed_at: '2026-12-10T11:10:00Z' },
        ],
        cpArtifacts: [
          { id: 7001, name: `embedded-recovery-checkpoint-${releaseTag}-attempt-1`, size_in_bytes: 9000, created_at: '2026-12-10T11:05:00Z' },
          { id: 7002, name: `embedded-recovery-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T11:05:30Z' },
          { id: 7003, name: `embedded-recovery-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T11:06:00Z' },
        ],
      });
      expect(cpRes.checkpoint_run_conclusion).toBe(cpConclusion);
      expect(cpRes.allow_fresh_oci_build).toBe(false);
    }

    // F08: Incomplete/missing evidence on cancelled/timed_out runs MUST fail closed!
    // 1. Cancelled during preflight
    await expect(
      runCheck({
        runConclusion: 'cancelled',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'cancelled', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/Release preflight must have succeeded in cancelled source run/);
    // 2. Timed out during Build release assets
    await expect(
      runCheck({
        runConclusion: 'timed_out',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'timed_out', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/Build release assets must have succeeded in timed_out source run/);
    // 3. Cancelled docker mid-upload (candidate without OCI archives, or slim without full)
    await expect(
      runCheck({
        runConclusion: 'cancelled',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'cancelled', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
        ],
        artifacts: [
          { id: 6001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
          { id: 6002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:08:00Z' },
        ],
      })
    ).rejects.toThrow(/without complete slim\+full OCI archives/);
    await expect(
      runCheck({
        runConclusion: 'timed_out',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'timed_out', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
        ],
        artifacts: [
          { id: 6001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
          { id: 6002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:08:00Z' },
          { id: 6003, name: `embedded-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T10:08:30Z' },
        ],
      })
    ).rejects.toThrow(/incomplete OCI archive set/);
    // 4. Reject all non-recoverable conclusions (success, skipped, neutral, action_required, stale, null)
    for (const badConclusion of ['success', 'skipped', 'neutral', 'action_required', 'stale', null]) {
      await expect(
        runCheck({
          runConclusion: badConclusion,
          jobs: [
            { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          ],
          artifacts: [],
        })
      ).rejects.toThrow(/conclusion in \[failure, timed_out, cancelled\]/);
    }

    // F09: Re-run failed jobs (Attempt 1 build+docker reused in Attempt 2; Attempt 2 ran package & failed in publish)!
    const attempt1BaseJobs = [
      { id: 10001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
      { id: 10002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
      { id: 10003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
      { id: 10004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
      { id: 10005, name: 'Update DockerHub overview', status: 'completed', conclusion: 'skipped', run_attempt: 1, started_at: '2026-12-10T10:12:01Z', completed_at: '2026-12-10T10:12:01Z' },
      { id: 10006, name: 'Package v2 release assets', status: 'completed', conclusion: 'failure', run_attempt: 1, started_at: '2026-12-10T10:12:05Z', completed_at: '2026-12-10T10:13:00Z' },
      { id: 10007, name: 'Publish GitHub Release', status: 'completed', conclusion: 'skipped', run_attempt: 1, started_at: '2026-12-10T10:13:01Z', completed_at: '2026-12-10T10:13:01Z' },
    ];
    const attempt1History = [{ attempt: 1, runStartedAt: '2026-12-10T10:00:00Z', jobs: attempt1BaseJobs }];

    const rerunFailedJobs = await runCheck({
      runAttempt: 2,
      runConclusion: 'failure',
      runStartedAt: '2026-12-10T12:00:00Z',
      historicalAttempts: attempt1History,
      jobs: [
        { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
        { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
        { name: 'Package v2 release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:03:00Z' },
        { name: 'Publish GitHub Release', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:03:05Z', completed_at: '2026-12-10T12:03:40Z' },
      ],
      artifacts: [
        { id: 8001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
        { id: 8002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:08:00Z' },
        { id: 8003, name: `embedded-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T10:08:30Z' },
        { id: 8004, name: `embedded-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T10:09:00Z' },
        { id: 8005, name: `v2-release-bundle-${releaseTag}-attempt-2`, size_in_bytes: 60000, created_at: '2026-12-10T12:02:30Z' },
      ],
    });
    expect(rerunFailedJobs).toMatchObject({
      failed_run_attempt: 2,
      build_assets_job_attempt: 1,
      release_assets_producer_attempt: 1,
      docker_job_attempt: 1,
      embedded_candidate_producer_attempt: 1,
      package_job_attempt: 2,
      release_assets_artifact_id: '8001',
      release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
      embedded_candidate_artifact_id: '8002',
      embedded_candidate_artifact_name: `embedded-candidate-${releaseTag}-attempt-1`,
      release_bundle_artifact_id: '8005',
      release_bundle_artifact_name: `v2-release-bundle-${releaseTag}-attempt-2`,
      allow_fresh_oci_build: false,
    });

    // F09 LIVE GitHub REST API shape (runs 49235691664 & 49212598423):
    // /attempts/2/jobs stamps run_attempt: 2 and new job IDs on reused Attempt 1 jobs (started_at < T2),
    // and returns reused skipped jobs with started_at >= T2 and completed_at from Attempt 1 (completed_at < started_at),
    // while artifacts retain -attempt-1 names and Attempt 1 timestamps!
    const liveApiRerunFailedJobs = await runCheck({
      runAttempt: 2,
      runConclusion: 'failure',
      runStartedAt: '2026-12-10T12:00:00Z',
      historicalAttempts: attempt1History,
      jobs: [
        { id: 20001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        { id: 20002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        { id: 20003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
        { id: 20004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
        { id: 20005, name: 'Update DockerHub overview', status: 'completed', conclusion: 'skipped', run_attempt: 2, started_at: '2026-12-10T12:00:02Z', completed_at: '2026-12-10T10:12:01Z' },
        { id: 20006, name: 'Package v2 release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:03:00Z' },
        { id: 20007, name: 'Publish GitHub Release', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:03:05Z', completed_at: '2026-12-10T12:03:40Z' },
        { id: 20008, name: 'Reconcile v2 Beta image aliases', status: 'completed', conclusion: 'skipped', run_attempt: 2, started_at: '2026-12-10T12:03:45Z', completed_at: '2026-12-10T10:13:02Z' },
      ],
      artifacts: [
        { id: 8001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
        { id: 8002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T10:08:00Z' },
        { id: 8003, name: `embedded-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T10:08:30Z' },
        { id: 8004, name: `embedded-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T10:09:00Z' },
        { id: 8005, name: `v2-release-bundle-${releaseTag}-attempt-2`, size_in_bytes: 60000, created_at: '2026-12-10T12:02:30Z' },
      ],
    });
    expect(liveApiRerunFailedJobs).toMatchObject({
      failed_run_attempt: 2,
      build_assets_job_attempt: 1,
      release_assets_producer_attempt: 1,
      docker_job_attempt: 1,
      embedded_candidate_producer_attempt: 1,
      package_job_attempt: 2,
      release_assets_artifact_id: '8001',
      release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
      embedded_candidate_artifact_id: '8002',
      embedded_candidate_artifact_name: `embedded-candidate-${releaseTag}-attempt-1`,
      release_bundle_artifact_id: '8005',
      release_bundle_artifact_name: `v2-release-bundle-${releaseTag}-attempt-2`,
      allow_fresh_oci_build: false,
    });

    // F09 + F11: Re-run failed jobs on BOTH source run (Attempt 2 reusing Attempt 1 release-assets)
    // and recovery checkpoint run (live GitHub API shape stamping run_attempt: 2 on reused Attempt 1 prepare+recover + skipped 1.x jobs with completed_at < started_at)!
    const sourcePreOciAttempt1Jobs = [
      { id: 11001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
      { id: 11002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
      { id: 11003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure', run_attempt: 1, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
      { id: 11004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'skipped', run_attempt: 1, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:05:35Z' },
    ];
    const cpAttempt1Jobs = [
      { id: 31001, name: 'Validate and prepare GitHub Release', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T11:00:10Z', completed_at: '2026-12-10T11:01:00Z' },
      { id: 31002, name: 'Inspect and publish Docker images', status: 'completed', conclusion: 'skipped', run_attempt: 1, started_at: '2026-12-10T11:01:01Z', completed_at: '2026-12-10T11:01:01Z' },
      { id: 31003, name: 'Recover v2 Beta single-image, MWN native, and GitHub Prerelease', status: 'completed', conclusion: 'success', run_attempt: 1, started_at: '2026-12-10T11:01:05Z', completed_at: '2026-12-10T11:10:00Z' },
      { id: 31004, name: 'publish_update_index / publish', status: 'completed', conclusion: 'failure', run_attempt: 1, started_at: '2026-12-10T11:10:05Z', completed_at: '2026-12-10T11:11:00Z' },
    ];
    const validReusedSourceCheckpointRecord = {
      schema_version: 2,
      original_failed_run_id: failedRunId,
      original_failed_run_attempt: 2,
      original_release_assets_artifact_id: '8101',
      original_release_assets_artifact_name: `release-assets-${releaseTag}-attempt-1`,
      original_release_assets_producer_attempt: 1,
      recovery_run_id: cpRunId,
      recovery_run_attempt: 1,
      release_tag: releaseTag,
      release_sha: releaseSha,
      slim_digest: `sha256:${'1'.repeat(64)}`,
      full_digest: `sha256:${'2'.repeat(64)}`,
      pairing_sha256: `sha256:${'3'.repeat(64)}`,
      compose_sha256: `sha256:${'4'.repeat(64)}`,
      slim_oci_tar_sha256: `sha256:${'5'.repeat(64)}`,
      full_oci_tar_sha256: `sha256:${'6'.repeat(64)}`,
      slim_oci_tar_size: 120000,
      full_oci_tar_size: 140000,
    };
    const reusedCheckpointFixture = {
      runAttempt: 2,
      runConclusion: 'failure',
      runStartedAt: '2026-12-10T10:30:00Z',
      historicalAttempts: [{ attempt: 1, runStartedAt: '2026-12-10T10:00:00Z', jobs: sourcePreOciAttempt1Jobs }],
      jobs: [
        { id: 12001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
        { id: 12002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
        { id: 12003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T10:30:05Z', completed_at: '2026-12-10T10:30:30Z' },
        { id: 12004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'skipped', run_attempt: 2, started_at: '2026-12-10T10:30:35Z', completed_at: '2026-12-10T10:05:35Z' },
      ],
      artifacts: [
        { id: 8101, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
      ],
      includeCheckpoint: true,
      cpAttempt: 2,
      cpConclusion: 'failure',
      cpStartedAt: '2026-12-10T13:00:00Z',
      cpHistoricalAttempts: [{ attempt: 1, runStartedAt: '2026-12-10T11:00:00Z', jobs: cpAttempt1Jobs }],
      cpJobs: [
        { id: 32001, name: 'Validate and prepare GitHub Release', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T11:00:10Z', completed_at: '2026-12-10T11:01:00Z' },
        { id: 32002, name: 'Inspect and publish Docker images', status: 'completed', conclusion: 'skipped', run_attempt: 2, started_at: '2026-12-10T13:00:01Z', completed_at: '2026-12-10T11:01:01Z' },
        { id: 32003, name: 'Recover v2 Beta single-image, MWN native, and GitHub Prerelease', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T11:01:05Z', completed_at: '2026-12-10T11:10:00Z' },
        { id: 32004, name: 'publish_update_index / publish', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T13:00:10Z', completed_at: '2026-12-10T13:01:00Z' },
      ],
      cpArtifacts: [
        { id: 9101, name: `embedded-recovery-checkpoint-${releaseTag}-attempt-1`, size_in_bytes: 9000, created_at: '2026-12-10T11:05:00Z' },
        { id: 9102, name: `embedded-recovery-oci-slim-${releaseTag}-attempt-1`, size_in_bytes: 120000, created_at: '2026-12-10T11:05:30Z' },
        { id: 9103, name: `embedded-recovery-oci-full-${releaseTag}-attempt-1`, size_in_bytes: 140000, created_at: '2026-12-10T11:06:00Z' },
      ],
    };
    const rerunFailedCheckpoint = await runCheck({
      ...reusedCheckpointFixture,
      checkpointRecord: validReusedSourceCheckpointRecord,
    });
    expect(rerunFailedCheckpoint).toMatchObject({
      failed_run_attempt: 2,
      release_assets_producer_attempt: 1,
      embedded_candidate_producer_attempt: null,
      checkpoint_run_attempt: 2,
      checkpoint_producer_attempt: 1,
      checkpoint_artifact_name: `embedded-recovery-checkpoint-${releaseTag}-attempt-1`,
      checkpoint_update_index_job_conclusion: 'failure',
      allow_fresh_oci_build: false,
    });
    // F11 via verifyV2RecoverySource: same failed_run_id with mismatched original_failed_run_attempt or artifact_id -> FAIL CLOSED!
    await expect(
      runCheck({
        ...reusedCheckpointFixture,
        checkpointRecord: { ...validReusedSourceCheckpointRecord, original_failed_run_attempt: 1 },
      })
    ).rejects.toThrow(/original_failed_run_attempt.*does not match/);
    await expect(
      runCheck({
        ...reusedCheckpointFixture,
        checkpointRecord: { ...validReusedSourceCheckpointRecord, original_release_assets_artifact_id: '9999' },
      })
    ).rejects.toThrow(/original_release_assets_artifact_id.*does not match/);

    // F09 negative checks: reject missing/out-of-range job.run_attempt, unmatched historical job,
    // Attempt 2 with zero genuinely executed jobs, causal DAG reversal, and cross-attempt-mixed artifacts!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 3, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:01:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/Invalid job run_attempt.*expected integer in 1\.\.2/);
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:01:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/Invalid job run_attempt/);
    // F09 negative: Attempt 2 job with started_at < attempt2.run_started_at that does NOT match any historical /attempts/{k}/jobs record -> FAIL CLOSED!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        historicalAttempts: attempt1History,
        jobs: [
          { id: 20001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          // Tampered/unmatched started_at that does not match Attempt 1's 10:01:05Z..10:05:00Z record
          { id: 20002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:06Z', completed_at: '2026-12-10T10:05:00Z' },
          { id: 20003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:00:30Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/did not match a unique verified historical attempt/);
    // F09 negative: Attempt 2 where NO job genuinely executed in Attempt 2 (only reused Attempt 1 jobs + skipped job) -> FAIL CLOSED!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        historicalAttempts: attempt1History,
        jobs: [
          { id: 20001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { id: 20002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { id: 20003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { id: 20004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
          { id: 20005, name: 'Update DockerHub overview', status: 'completed', conclusion: 'skipped', run_attempt: 2, started_at: '2026-12-10T12:00:02Z', completed_at: '2026-12-10T10:12:01Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/has no jobs that genuinely executed in attempt 2/);
    // F09 negative: Attempt 2 failed job carrying Attempt 1 timestamp (< T2) -> FAIL CLOSED!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        historicalAttempts: attempt1History,
        jobs: [
          { id: 20001, name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { id: 20002, name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { id: 20003, name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { id: 20004, name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
          { id: 20006, name: 'Package v2 release assets', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T10:12:05Z', completed_at: '2026-12-10T10:13:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/only succeeded jobs may be reused across attempts/);
    // Causal DAG reversal: Build release assets (attempt 2) newer than Docker (attempt 1) -> FAIL CLOSED!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        historicalAttempts: attempt1History,
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:02:00Z' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T12:02:05Z', completed_at: '2026-12-10T12:02:30Z' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
          { name: 'Package v2 release assets', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:03:00Z', completed_at: '2026-12-10T12:04:00Z' },
        ],
        artifacts: [],
      })
    ).rejects.toThrow(/Cross-attempt job ordering violation/);
    // Artifact created outside producing job's [started_at, completed_at] window -> FAIL CLOSED!
    await expect(
      runCheck({
        runAttempt: 2,
        runStartedAt: '2026-12-10T12:00:00Z',
        historicalAttempts: attempt1History,
        jobs: [
          { name: 'Release preflight', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:00:10Z', completed_at: '2026-12-10T10:01:00Z' },
          { name: 'Build release assets', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:01:05Z', completed_at: '2026-12-10T10:05:00Z' },
          { name: 'Inspect GitHub Release state', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:05Z', completed_at: '2026-12-10T10:05:30Z' },
          { name: 'Build and publish Docker images', status: 'completed', conclusion: 'success', run_attempt: 2, started_at: '2026-12-10T10:05:35Z', completed_at: '2026-12-10T10:12:00Z' },
          { name: 'Package v2 release assets', status: 'completed', conclusion: 'failure', run_attempt: 2, started_at: '2026-12-10T12:00:10Z', completed_at: '2026-12-10T12:03:00Z' },
        ],
        artifacts: [
          { id: 8001, name: `release-assets-${releaseTag}-attempt-1`, size_in_bytes: 50000, created_at: '2026-12-10T10:04:30Z' },
          { id: 8002, name: `embedded-candidate-${releaseTag}-attempt-1`, size_in_bytes: 8000, created_at: '2026-12-10T12:01:00Z' },
        ],
      })
    ).rejects.toThrow(/outside producing job.*Build and publish Docker images/);
  });

  it('computes streaming SHA-256 on multi-chunk OCI archives without full-file readFileSync/read_bytes (F10)', async () => {
    const {
      sha256FileStreaming,
      verifyV2OciArchiveAgainstEvidence,
    } = await import('../bin/release/verify-v2-recovery-source.mjs');

    const scratch = mkdtempSync(path.join(tmpdir(), 'cpamp-f10-streaming-sha256-'));
    try {
      // >2.5 MiB buffer exercises multiple 1 MiB stream chunks.
      const archiveBytes = Buffer.alloc(2 * 1024 * 1024 + 512 * 1024 + 137);
      for (let i = 0; i < archiveBytes.length; i += 4099) {
        archiveBytes[i] = i & 0xff;
      }
      const expectedSha = `sha256:${createHash('sha256').update(archiveBytes).digest('hex')}`;
      const ociPath = path.join(scratch, 'slim.oci.tar');
      writeFileSync(ociPath, archiveBytes);

      const streamed = await sha256FileStreaming(ociPath);
      expect(streamed).toEqual({ size: archiveBytes.length, sha256: expectedSha });

      const manifestDigest = `sha256:${'a'.repeat(64)}`;
      const evidence = {
        schemaVersion: 2,
        images: {
          slim: {
            archive: 'slim.oci.tar',
            archiveSHA256: expectedSha,
            archiveSize: archiveBytes.length,
            manifestDigest,
          },
        },
      };
      const pairing = {
        images: {
          slim: { manifest_digest: manifestDigest },
        },
      };
      const verified = await verifyV2OciArchiveAgainstEvidence({
        ociPath,
        role: 'slim',
        evidence,
        pairing,
      });
      expect(verified).toEqual({
        role: 'slim',
        archive_sha256: expectedSha,
        archive_size: archiveBytes.length,
        manifest_digest: manifestDigest,
      });

      // Missing file & directory fail cleanly.
      await expect(sha256FileStreaming(path.join(scratch, 'missing.oci.tar'))).rejects.toThrow(
        /Missing file for SHA-256 verification/
      );
      await expect(sha256FileStreaming(scratch)).rejects.toThrow(
        /Missing file for SHA-256 verification/
      );

      // Size mismatch fails cleanly even with updated expected SHA.
      await expect(
        verifyV2OciArchiveAgainstEvidence({
          ociPath,
          role: 'slim',
          evidence: {
            ...evidence,
            images: { slim: { ...evidence.images.slim, archiveSize: archiveBytes.length + 1 } },
          },
          pairing,
        })
      ).rejects.toThrow(/size mismatch/);

      // Single-byte alteration fails SHA-256 check cleanly.
      const altered = Buffer.from(archiveBytes);
      altered[archiveBytes.length - 1] ^= 0xff;
      writeFileSync(ociPath, altered);
      await expect(
        verifyV2OciArchiveAgainstEvidence({ ociPath, role: 'slim', evidence, pairing })
      ).rejects.toThrow(/SHA-256 mismatch/);
    } finally {
      rmSync(scratch, { recursive: true, force: true });
    }

    // Static regression check: none of the OCI archive hashers use full-file readFileSync / read_bytes on .oci.tar.
    const verifySourceText = readFileSync(
      path.join(repoRoot, 'bin', 'release', 'verify-v2-recovery-source.mjs'),
      'utf8'
    );
    const renderComposeText = readFileSync(
      path.join(repoRoot, 'bin', 'release', 'render-embedded-compose.mjs'),
      'utf8'
    );
    const verifyCandidatePy = readFileSync(
      path.join(repoRoot, 'bin', 'release', 'verify-embedded-candidate.py'),
      'utf8'
    );
    const recoveryWorkflowText = readWorkflow('release-publish-recovery.yml');
    expect(verifySourceText).toContain('createReadStream');
    expect(verifySourceText).not.toMatch(/readFileSync\s*\(\s*ociPath/);
    expect(renderComposeText).not.toMatch(/readFileSync\s*\(\s*ociTarPath/);
    expect(verifyCandidatePy).toContain('def sha256_file_streaming(');
    expect(verifyCandidatePy).toContain('sha256_file_streaming(path)');
    expect(verifyCandidatePy).not.toMatch(/\bpath\.read_bytes\(\)/);
    expect(recoveryWorkflowText).toContain('sha256AndSizeStreaming');
    expect(recoveryWorkflowText).not.toContain('const bytes = readFileSync(filePath)');
  });

  it('scopes Telegram secrets to the delivery step', () => {
    const workflow = readWorkflow('release.yml');
    const notifyJob = jobBlock(workflow, 'notify_telegram');
    const stepsOffset = notifyJob.indexOf('\n    steps:');
    const jobConfiguration = notifyJob.slice(0, stepsOffset);
    const deliveryStep = notifyJob.slice(notifyJob.indexOf('- name: Send Telegram'));

    expect(jobConfiguration).not.toContain('TELEGRAM_BOT_TOKEN');
    expect(jobConfiguration).not.toContain('TELEGRAM_CHAT_ID');
    expect(deliveryStep).toContain('TELEGRAM_BOT_TOKEN: ${{ secrets.TELEGRAM_BOT_TOKEN }}');
    expect(deliveryStep).toContain('TELEGRAM_CHAT_ID: ${{ secrets.TELEGRAM_CHAT_ID }}');
  });

  it('keeps published Release reruns idempotent and fail-closed', () => {
    const workflow = readWorkflow('release.yml');
    const inspectJob = jobBlock(workflow, 'inspect_github_release');
    const dockerJob = jobBlock(workflow, 'build_and_push_docker');
    const packageJob = jobBlock(workflow, 'package_release_assets');
    const publishJob = jobBlock(workflow, 'publish_github_release');

    expect(inspectJob).toContain('name: Resolve GitHub Release state');
    expect(inspectJob).toContain('bin/release/verify-published-release.mjs');
    expect(inspectJob).toContain('--allow-missing-assets "${allow_missing}"');
    expect(inspectJob).toContain('only missing assets will be uploaded');
    expect(inspectJob).toContain('matching_release_count');
    expect(inspectJob).toContain('multiple entries for ${RELEASE_TAG}');
    expect(dockerJob).toContain('- inspect_github_release');
    expect(packageJob).toContain('- inspect_github_release');
    expect(packageJob).toContain('- build_and_push_docker');
    expect(publishJob).toContain('- inspect_github_release');
    expect(publishJob).toContain('- package_release_assets');
    expect(publishJob).toContain("V1_PUBLISH: ${{ needs.inspect_github_release.outputs.publish }}");
    expect(publishJob).toContain("V2_PUBLISH: ${{ needs.package_release_assets.outputs.publish }}");
    expect(publishJob).toContain("if: steps.target.outputs.publish == 'true'");
    expect(workflow.indexOf('  inspect_github_release:')).toBeLessThan(
      workflow.indexOf('  build_and_push_docker:')
    );
    expect(inspectJob).toContain('overwrite_files: false');
    expect(packageJob).toContain('overwrite_files: false');
  });

  it('uploads every new Release as a draft and publishes only after verification', () => {
    const workflow = readWorkflow('release.yml');
    const inspectJob = jobBlock(workflow, 'inspect_github_release');
    const packageJob = jobBlock(workflow, 'package_release_assets');
    const publishJob = jobBlock(workflow, 'publish_github_release');

    expect(inspectJob).toContain('contents: write');
    expect(inspectJob).toContain('verification_mode=draft');
    expect(inspectJob).toContain('draft: true');
    expect(inspectJob).toContain('Resolve prepared GitHub Release id');
    expect(inspectJob).toContain('release_id: ${{ steps.prepared_release.outputs.release_id }}');
    expect(inspectJob).toContain('Verify prepared draft Release');
    expect(inspectJob).toContain('/releases/${RELEASE_ID}');
    expect(packageJob).toContain('contents: write');
    expect(packageJob).toContain('draft: true');
    expect(packageJob).toContain('Verify prepared v2 draft Release');
    expect(publishJob).toContain('Publish verified draft GitHub Release');
    expect(publishJob).toContain(
      "if: steps.target.outputs.publish == 'true' && steps.target.outputs.finalize == 'true'"
    );
    expect(publishJob).toContain('--request PATCH');
    expect(publishJob).toContain(
      'RELEASE_ID: ${{ steps.target.outputs.release_id }}'
    );
    expect(publishJob).toContain(
      '"${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/releases/${RELEASE_ID}"'
    );
    expect(publishJob).not.toContain('/releases/tags/${RELEASE_TAG}');
    expect(publishJob).toContain('draft: false');
    expect(publishJob).toContain('--mode published');
    expect(publishJob).toContain(
      'Verified draft GitHub Release published after all assets were uploaded.'
    );
    expect(inspectJob).toContain('echo "state=${verification_mode}"');
    expect(inspectJob).toContain('echo "state=missing"');
  });

  it('prevents automatic Telegram delivery on workflow reruns', () => {
    const workflow = readWorkflow('release.yml');
    const notifyJob = jobBlock(workflow, 'notify_telegram');

    expect(notifyJob).toContain('github.run_attempt == 1');
    expect(notifyJob).toContain('run: bash bin/release/send-telegram-release.sh');
    expect(telegramScript).not.toContain('--retry');
    expect(telegramScript).not.toContain('--retry-all-errors');
  });

  it('preserves false-valued GitHub API booleans during release recovery', () => {
    const workflow = readWorkflow('release-publish-recovery.yml');
    const booleanFilter = 'if type == "boolean" then tostring else empty end';

    expect(workflow).toContain(`.expired | ${booleanFilter}`);
    expect(workflow.match(new RegExp(`\\.draft \\| ${booleanFilter}`, 'g'))).toHaveLength(2);
    expect(workflow).not.toMatch(/\.(?:expired|draft)\s*\/\/\s*empty/);
  });

  it('allows release recovery to revalidate its prepared draft before publishing images', () => {
    const workflow = readWorkflow('release-publish-recovery.yml');
    const dockerJob = jobBlock(workflow, 'build_and_push_docker');
    const stepsOffset = dockerJob.indexOf('\n    steps:');
    const jobConfiguration = dockerJob.slice(0, stepsOffset);

    expect(jobConfiguration).toContain('contents: write');
    expect(jobConfiguration).toContain('packages: write');
    expect(dockerJob).toContain(
      'name: Revalidate prepared GitHub Release before registry mutation'
    );
    expect(dockerJob).toContain(
      '"${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/releases/${RELEASE_ID}"'
    );
  });

  it('provides a validated explicit Telegram recovery workflow', () => {
    const workflow = readWorkflow('release-telegram-recovery.yml');
    const notifyJob = jobBlock(workflow, 'notify');
    const stepsOffset = notifyJob.indexOf('\n    steps:');
    const jobConfiguration = notifyJob.slice(0, stepsOffset);
    const deliveryStep = notifyJob.slice(notifyJob.indexOf('- name: Send Telegram'));

    expect(workflow).toContain('workflow_dispatch:');
    expect(workflow).toContain('confirm_resend:');
    expect(workflow).toContain('type: boolean');
    expect(notifyJob).toContain('refs/heads/main');
    expect(notifyJob).toContain('refs/heads/v2');
    expect(notifyJob).toContain('v2ReleaseLinePolicy');
    expect(notifyJob).toContain('assertV2ChannelRecoveryAllowed');
    expect(notifyJob).toContain('name: Validate tagged release provenance');
    expect(notifyJob).not.toContain('git checkout --detach');
    expect(notifyJob).toContain('git merge-base --is-ancestor "${RELEASE_SHA}" origin/main');
    expect(notifyJob).toContain('git merge-base --is-ancestor "${release_dev_sha}" origin/dev');
    expect(notifyJob).toContain('git merge-base --is-ancestor "${RELEASE_SHA}" origin/v2');
    expect(notifyJob).toContain('--main-ref "${RELEASE_SHA}"');
    expect(notifyJob).toContain('--dev-ref "${release_dev_sha}"');
    expect(notifyJob).toContain('--allow-v2-beta');
    expect(notifyJob).toContain('--allow-v2-ancestor');
    expect(notifyJob).toContain('--v2-ref "${V2_SOURCE_REF}"');
    expect(notifyJob).toContain('"docs/release-notes/${RELEASE_TAG}-ja.md"');
    expect(notifyJob).toContain('git show "${release_sha}:docs/release-posts/');
    expect(notifyJob).toContain('--mode metadata');
    expect(notifyJob).toContain('--dry-run false');
    expect(jobConfiguration).not.toContain('TELEGRAM_BOT_TOKEN');
    expect(jobConfiguration).not.toContain('TELEGRAM_CHAT_ID');
    expect(deliveryStep).toContain("TELEGRAM_STRICT: 'true'");
    expect(deliveryStep).toContain(
      'RELEASE_POST_PATH: ${{ steps.release_source.outputs.release_post }}'
    );
    expect(deliveryStep).toContain('run: bash bin/release/send-telegram-release.sh');
  });
  it('accepts v2 Stable Telegram recovery from refs/heads/main and rejects refs/heads/v2', () => {
    const workflow = parseYaml(readWorkflow('release-telegram-recovery.yml'));
    const step = workflow.jobs.notify.steps.find((s) => s.id === 'release_source');
    const nodeSnippetMatch = step.run.match(/<<'NODE'\n([\s\S]*?)\nNODE/);
    expect(nodeSnippetMatch).toBeTruthy();
    const ok = spawnSync(
      process.execPath,
      ['--input-type=module', '-', 'v2.0.0', 'refs/heads/main'],
      { cwd: repoRoot, encoding: 'utf8', input: nodeSnippetMatch[1] }
    );
    expect(ok.status, ok.stderr).toBe(0);
    expect(ok.stdout.trim()).toBe('2 false stable origin/main');

    const wrongBranch = spawnSync(
      process.execPath,
      ['--input-type=module', '-', 'v2.0.0', 'refs/heads/v2'],
      { cwd: repoRoot, encoding: 'utf8', input: nodeSnippetMatch[1] }
    );
    expect(wrongBranch.status).not.toBe(0);
    expect(wrongBranch.stderr).toContain('v2 stable recovery requires refs/heads/main');
  });

  it('does not retain the main-only standalone Demo and Docs workflow', () => {
    expect(existsSync(path.join(workflowDir, 'demo-docs-check.yml'))).toBe(false);
  });

  // The demo and docs moved to cpamp-demo.seakee.dev / cpamp-docs.seakee.dev;
  // the legacy Pages origin keeps working only through the static redirect site.
  it('publishes the legacy Pages redirect site from main alone', () => {
    const workflow = parseYaml(readWorkflow('demo-pages.yml'));
    const build = workflow.jobs.build;
    const upload = build.steps.find((step) => step.uses?.startsWith('actions/upload-pages-artifact'));
    const checkout = build.steps.find((step) => step.uses?.startsWith('actions/checkout'));

    expect(workflow.on.push.branches).toEqual(['main']);
    expect(Object.keys(workflow.on)).not.toContain('pull_request');
    expect(workflow.concurrency).toEqual({ group: 'pages', 'cancel-in-progress': false });
    expect(workflow.permissions).toEqual({
      contents: 'read',
      pages: 'write',
      'id-token': 'write',
    });
    expect(upload.with.path).toBe('dist/pages');
    expect(checkout.uses).toMatch(/^actions\/checkout@[0-9a-f]{40}$/);
    expect(upload.uses).toMatch(/^actions\/upload-pages-artifact@[0-9a-f]{40}$/);
    expect(build.steps.map((step) => step.run ?? '').join('\n')).toContain(
      'cp -R bin/pages-redirect/. dist/pages/'
    );
    for (const step of build.steps.filter((entry) => entry.run)) {
      expect(step.run).not.toContain('npm ci');
      expect(step.run).not.toContain('docs');
      expect(step.run).not.toContain('build:demo');
    }
    for (const file of ['index.html', '404.html', '.nojekyll']) {
      expect(existsSync(path.join(repoRoot, 'bin', 'pages-redirect', file)), file).toBe(true);
    }
  });

  it('keeps GitHub Actions dependency updates on the integration branch', () => {
    expect(dependabotConfig).toContain('package-ecosystem: github-actions');
    expect(dependabotConfig).toContain('target-branch: dev');
    expect(dependabotConfig).toContain('interval: weekly');
  });

  it('does not retain retired Phase 4a qualification workflows or Beta private candidate audit steps', () => {
    for (const name of [
      'qualification-aut03.yml',
      'qualification-bak01.yml',
      'qualification-bak02.yml',
      'qualification-src11.yml',
    ]) {
      expect(existsSync(path.join(repoRoot, '.github', 'workflows', name)), name).toBe(false);
    }
    const scopeJob = jobBlock(readWorkflow('pr-check.yml'), 'changes');
    expect(scopeJob).not.toContain('check-v2-private-candidate.py');
    expect(scopeJob).not.toContain('test_fresh*_proof.py');
  });

  it('keeps pr-check Fresh adoption pinned to the exact linux/amd64 CPA v8 entry in cpa-v8-pins.json', () => {
    const pins = JSON.parse(
      readFileSync(path.join(repoRoot, 'bin', 'release', 'cpa-v8-pins.json'), 'utf8')
    );
    const linuxAmd64 = pins.platforms['linux/amd64'];
    expect(linuxAmd64).toBeDefined();

    const managerJob = jobBlock(readWorkflow('pr-check.yml'), 'manager-server');
    expect(managerJob).toContain("needs.changes.outputs.manager_server == 'true'");
    expect(managerJob).toContain("needs.changes.outputs.manager_runtime == 'true'");
    expect(managerJob).toContain("needs.changes.outputs.fresh_adoption_cpa == 'true'");

    const freshStep = stepBlock(
      managerJob,
      'Verify Fresh adoption with exact CPA v8 and Supervisor'
    );
    expect(freshStep).toContain("needs.changes.outputs.fresh_adoption_cpa == 'true'");
    expect(freshStep).toContain(
      "github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.changes.outputs.manager_runtime == 'true'"
    );
    const expectedUrl = `https://github.com/${pins.repository}/releases/download/v${pins.version}/${linuxAmd64.assetName}`;
    expect(freshStep).toContain(expectedUrl);
    expect(freshStep).toContain(
      `${linuxAmd64.archiveSha256} "\${inputs}/v8/cpa.tar.gz"`
    );
    expect(freshStep).toContain(
      `${linuxAmd64.executableSha256} "\${inputs}/v8/cli-proxy-api"`
    );
    expect(freshStep).toContain(
      `CPAMP_TEST_CPA_LEGACY_ARCHIVE_SHA256=${linuxAmd64.archiveSha256}`
    );
    expect(freshStep).not.toContain("productionAcceptance='pending'");

    for (const stale of ['8.1.12', '0632a5dd', '7ab39886', '8.0.55', 'e48c85c7']) {
      expect(freshStep).not.toContain(stale);
    }
  });
});
