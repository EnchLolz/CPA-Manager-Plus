import { execFileSync, spawnSync } from 'node:child_process';
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { generateReleaseInfo } from '../bin/release/generate-release-info.mjs';
import {
  buildExpectedReleaseAssets,
  expectedReleaseAssetNames,
} from '../bin/release/verify-published-release.mjs';
import { parse } from 'yaml';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const workflowDir = path.join(repoRoot, '.github', 'workflows');
const readWorkflow = (name) => readFileSync(path.join(workflowDir, name), 'utf8');
const dependabotConfig = readFileSync(path.join(repoRoot, '.github', 'dependabot.yml'), 'utf8');
const pullRequestTemplate = readFileSync(
  path.join(repoRoot, '.github', 'pull_request_template.md'),
  'utf8'
);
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

  it('retargets unsupported pull request targets without executing contributor code', () => {
    const workflow = readWorkflow('main-promotion.yml');
    const targetJob = jobBlock(workflow, 'retarget');

    expect(workflow).toContain('pull_request_target:');
    expect(workflow).toContain('branches-ignore:');
    expect(workflow).toMatch(/branches-ignore:\s*\n\s+- dev\s*\n\s+- v2\s*\n\s+- v2-governance/);
    expect(workflow).toContain("github.event.pull_request.base.ref != 'dev'");
    expect(workflow).toContain("github.event.pull_request.base.ref != 'v2'");
    expect(workflow).toContain("github.event.pull_request.base.ref != 'v2-governance'");
    expect(workflow).toContain(
      'github.event.pull_request.head.repo.full_name != github.repository'
    );
    expect(targetJob).toContain('PR_TARGET_APP_ID');
    expect(targetJob).toContain('PR_TARGET_PRIVATE_KEY');
    expect(targetJob).toContain('permission-pull-requests: write');
    expect(targetJob).toContain('const targetsV2 = current.base.ref === "v2";');
    expect(targetJob).toContain('const targetsV2Governance = current.base.ref === "v2-governance";');
    expect(targetJob).toContain('targetsDev || targetsV2 || targetsV2Governance || isDevPromotion');
    expect(targetJob).toContain('github.rest.pulls.update');
    expect(targetJob).toContain('base: "dev"');
    expect(targetJob).not.toContain('actions/checkout@');
    expect(targetJob).not.toContain('github.event.pull_request.head.sha');
  });

  it('executes main-promotion retarget script accurately across allowed, disallowed, and stale-event cases', async () => {
    const workflow = parse(readWorkflow('main-promotion.yml'));
    const retargetStep = workflow.jobs.retarget.steps.find(
      (step) => step.name === 'Retarget pull request to dev'
    );
    expect(retargetStep?.with?.script).toBeTypeOf('string');

    const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
    const runScript = new AsyncFunction('github', 'context', 'core', retargetStep.with.script);

    const invoke = async ({ payloadBase, currentBase, headRepo = 'cpamp-hq/cpamp', headRef = 'feat/test' }) => {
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

    // Allowed integration targets and same-repo dev -> main promotion stay untouched.
    for (const tc of [
      { name: 'dev target', currentBase: 'dev' },
      { name: 'v2 target', currentBase: 'v2' },
      { name: 'v2-governance target', currentBase: 'v2-governance' },
      { name: 'same-repo dev -> main promotion', currentBase: 'main', headRef: 'dev', headRepo: 'cpamp-hq/cpamp' },
      { name: 'stale payload already retargeted to v2-governance', payloadBase: 'feat/unknown', currentBase: 'v2-governance' },
      { name: 'stale payload already retargeted to v2', payloadBase: 'feat/unknown', currentBase: 'v2' },
      { name: 'stale payload already retargeted to dev', payloadBase: 'feat/unknown', currentBase: 'dev' },
    ]) {
      const res = await invoke(tc);
      expect(res.updates, tc.name).toEqual([]);
      expect(res.failures, tc.name).toEqual([]);
      expect(res.infos.length, tc.name).toBeGreaterThan(0);
    }

    // Disallowed targets (fork dev -> main, non-dev -> main, unknown base) retarget to dev.
    for (const tc of [
      { name: 'fork dev -> main', currentBase: 'main', headRef: 'dev', headRepo: 'external-fork/cpamp' },
      { name: 'non-dev -> main', currentBase: 'main', headRef: 'feat/hotfix', headRepo: 'cpamp-hq/cpamp' },
      { name: 'unknown target branch', currentBase: 'feat/other', headRef: 'feat/child' },
    ]) {
      const res = await invoke(tc);
      expect(res.failures, tc.name).toEqual([]);
      expect(res.updates, tc.name).toEqual([
        { owner: 'cpamp-hq', repo: 'cpamp', pull_number: 1374, base: 'dev' },
      ]);
      expect(res.notices.length, tc.name).toBe(1);
    }
  });

  it('documents dev, v2, and v2-governance as supported pull request targets', () => {
    expect(pullRequestTemplate).toContain('Community and 1.x maintenance PRs must target `dev`');
    expect(pullRequestTemplate).toContain('Approved v2 implementation\n> PRs target `v2`');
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

  it('keeps the Demo build inside the stable required-check aggregate', () => {
    const workflow = readWorkflow('pr-check.yml');
    const demoJob = jobBlock(workflow, 'demo');
    const requiredJob = jobBlock(workflow, 'required');

    expect(demoJob).toContain('name: Demo');
    expect(demoJob).toContain('npm --workspace apps/web run build:demo:bundle');
    expect(demoJob).not.toContain('docs');
    expect(requiredJob).toContain('\n      - demo\n');
    expect(requiredJob).toContain("DEMO_RESULT: ${{ needs['demo'].result }}");
    expect(requiredJob).toContain('"Demo:${DEMO_RESULT}"');
  });

  it('keeps the legacy Pages workflow as a static redirect deployment only', () => {
    const workflow = readWorkflow('demo-pages.yml');
    const buildJob = jobBlock(workflow, 'build');

    expect(workflow).toContain('push:');
    expect(workflow).toMatch(/branches:\s*\n\s+- main\n/);
    expect(workflow).toContain('pages: write');
    expect(workflow).toContain('id-token: write');
    expect(workflow).toMatch(/concurrency:\s*\n\s+group: pages\s*\n\s+cancel-in-progress: false/);
    expect(buildJob).toContain('cp -R bin/pages-redirect/. dist/pages/');
    expect(buildJob).not.toContain('npm ci');
    expect(buildJob).not.toContain('build:demo');
    expect(buildJob).not.toContain('docs:build');
    expect(workflow).not.toContain('apps/docs');
  });

  it('always calls the security workflow and waits for it in Required checks', () => {
    const workflow = parse(readWorkflow('pr-check.yml'));
    const security = parse(readWorkflow('security.yml'));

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
      const workflow = parse(readWorkflow('pr-check.yml'));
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

  it('keeps release content validation inside the stable required-check aggregate', () => {
    const workflow = readWorkflow('pr-check.yml');
    const releaseJob = jobBlock(workflow, 'release-content');
    const requiredJob = jobBlock(workflow, 'required');

    expect(releaseJob).toContain('name: Release Content');
    expect(releaseJob).toContain('--changed-content --null');
    expect(releaseJob).toContain('--diff-filter=A -z');
    expect(requiredJob).toContain('- release-content');
    expect(requiredJob).toContain("RELEASE_CONTENT_RESULT: ${{ needs['release-content'].result }}");
    expect(requiredJob).toContain('"Release Content:${RELEASE_CONTENT_RESULT}"');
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

  it('uses NUL-delimited Git paths before classification and release validation', () => {
    const workflow = readWorkflow('pr-check.yml');

    expect(workflow).toContain('git diff --name-only --no-renames -z');
    expect(workflow).toContain('git show --pretty=format: --name-only --no-renames -z');
    expect(workflow).toContain('classify-pr-checks.mjs --null');
  });

  it('serializes every publishing stage behind release preflight', () => {
    const workflow = readWorkflow('release.yml');
    for (const jobName of [
      'build_release_assets',
      'inspect_github_release',
      'build_and_push_docker',
      'publish_github_release',
      'notify_telegram',
    ]) {
      const job = jobBlock(workflow, jobName);
      expect(
        /needs:\s*preflight|needs:[\s\S]*?\n\s+- preflight/.test(job),
        `${jobName} must depend on preflight`
      ).toBe(true);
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
    const publishJob = jobBlock(workflow, 'publish_github_release');

    expect(inspectJob).toContain('name: Resolve GitHub Release state');
    expect(inspectJob).toContain('bin/release/verify-published-release.mjs');
    expect(inspectJob).toContain('--allow-missing-assets "${allow_missing}"');
    expect(inspectJob).toContain('only missing assets will be uploaded');
    expect(inspectJob).toContain('matching_release_count');
    expect(inspectJob).toContain('multiple entries for ${RELEASE_TAG}');
    expect(dockerJob).toContain('- inspect_github_release');
    expect(publishJob).toContain('- inspect_github_release');
    expect(publishJob).toContain("if: needs.inspect_github_release.outputs.publish == 'true'");
    expect(workflow.indexOf('  inspect_github_release:')).toBeLessThan(
      workflow.indexOf('  build_and_push_docker:')
    );
    expect(inspectJob).toContain('overwrite_files: false');
  });

  it('uploads every new Release as a draft and publishes only after verification', () => {
    const workflow = readWorkflow('release.yml');
    const inspectJob = jobBlock(workflow, 'inspect_github_release');
    const publishJob = jobBlock(workflow, 'publish_github_release');

    expect(inspectJob).toContain('contents: write');
    expect(inspectJob).toContain('verification_mode=draft');
    expect(inspectJob).toContain('draft: true');
    expect(inspectJob).toContain('Resolve prepared GitHub Release id');
    expect(inspectJob).toContain('release_id: ${{ steps.prepared_release.outputs.release_id }}');
    expect(inspectJob).toContain('Verify prepared draft Release');
    expect(inspectJob).toContain('/releases/${RELEASE_ID}');
    expect(publishJob).toContain('Publish verified draft GitHub Release');
    expect(publishJob).toContain(
      "if: needs.inspect_github_release.outputs.publish == 'true' && needs.inspect_github_release.outputs.finalize == 'true'"
    );
    expect(publishJob).toContain('--request PATCH');
    expect(publishJob).toContain(
      'RELEASE_ID: ${{ needs.inspect_github_release.outputs.release_id }}'
    );
    expect(publishJob).toContain(
      '"${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/releases/${RELEASE_ID}"'
    );
    const parsedReleaseWorkflow = parse(workflow);
    const publishDraftStep = parsedReleaseWorkflow.jobs.publish_github_release.steps.find(
      (step) => step.name === 'Publish verified draft GitHub Release'
    );
    expect(publishDraftStep?.run).not.toContain('/releases/tags/${RELEASE_TAG}');
    expect(publishJob).toContain('draft: false');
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
    expect(notifyJob).toContain('name: Validate tagged release provenance');
    expect(notifyJob).not.toContain('git checkout --detach');
    expect(notifyJob).toContain('git merge-base --is-ancestor "${RELEASE_SHA}" origin/main');
    expect(notifyJob).toContain('git merge-base --is-ancestor "${release_dev_sha}" origin/dev');
    expect(notifyJob).toContain('--main-ref "${RELEASE_SHA}"');
    expect(notifyJob).toContain('--dev-ref "${release_dev_sha}"');
    expect(notifyJob).toContain('git show "${release_sha}:docs/release-posts/');
    expect(notifyJob).toContain('--mode metadata');
    expect(jobConfiguration).not.toContain('TELEGRAM_BOT_TOKEN');
    expect(jobConfiguration).not.toContain('TELEGRAM_CHAT_ID');
    expect(deliveryStep).toContain("TELEGRAM_STRICT: 'true'");
    expect(deliveryStep).toContain(
      'RELEASE_POST_PATH: ${{ steps.release_source.outputs.release_post }}'
    );
    expect(deliveryStep).toContain('run: bash bin/release/send-telegram-release.sh');
  });

  it('keeps GitHub Actions dependency updates on the integration branch', () => {
    expect(dependabotConfig).toContain('package-ecosystem: github-actions');
    expect(dependabotConfig).toContain('target-branch: dev');
    expect(dependabotConfig).toContain('interval: weekly');
  });

  it('keeps update-index-publish.yml reusable-only and enforces protected recovery source refs', () => {
    const publishText = readWorkflow('update-index-publish.yml');
    const publishParsed = parse(publishText);

    expect(publishParsed.on).not.toHaveProperty('workflow_dispatch');
    expect(publishParsed.on).toHaveProperty('workflow_call');
    expect(publishParsed.concurrency).toBeUndefined();
    expect(publishParsed.on.workflow_call.inputs.maintenance).toMatchObject({
      type: 'boolean',
      default: false,
    });
    expect(publishParsed.on.workflow_call.inputs.dry_run).toMatchObject({
      type: 'boolean',
      default: false,
    });

    const publishJob = jobBlock(publishText, 'publish');
    expect(publishJob).toContain('MAINTENANCE_MODE: ${{ inputs.maintenance }}');
    expect(publishJob).toContain('DRY_RUN: ${{ inputs.dry_run }}');
    expect(publishJob).toContain('publish_args+=(--maintenance)');
    expect(publishJob).toContain('publish_args+=(--dry-run)');
    expect(publishJob).toContain('node bin/release/publish-update-index.mjs');

    const recoveryText = readWorkflow('update-index-recovery.yml');
    const recoveryParsed = parse(recoveryText);
    expect(recoveryParsed.concurrency).toEqual({
      group: 'release-publish',
      'cancel-in-progress': false,
    });
    expect(recoveryParsed.on.workflow_dispatch.inputs.maintenance).toMatchObject({
      type: 'boolean',
      default: false,
    });
    expect(recoveryParsed.on.workflow_dispatch.inputs.dry_run).toMatchObject({
      type: 'boolean',
      default: false,
    });
    expect(recoveryParsed.jobs.reconcile.needs).toBe('validate_source');
    expect(recoveryParsed.jobs.reconcile.uses).toBe('./.github/workflows/update-index-publish.yml');
    expect(recoveryParsed.jobs.reconcile.with).toMatchObject({
      maintenance: '${{ inputs.maintenance }}',
      dry_run: '${{ inputs.dry_run }}',
    });

    const validateJob = jobBlock(recoveryText, 'validate_source');
    expect(validateJob).toContain('refs/heads/maint/1.14');
    expect(validateJob).toContain('refs/heads/main');
    expect(validateJob).toContain('exit 1');
  });

  it('wires maint/1.14 protected maintenance source in release.yml', () => {
    const workflowText = readWorkflow('release.yml');
    const preflightJob = jobBlock(workflowText, 'preflight');
    const releaseGateJob = jobBlock(workflowText, 'release_gate');
    const inspectJob = jobBlock(workflowText, 'inspect_github_release');
    const dockerJob = jobBlock(workflowText, 'build_and_push_docker');
    const publishReleaseJob = jobBlock(workflowText, 'publish_github_release');
    const publishIndexJob = jobBlock(workflowText, 'publish_update_index');

    expect(preflightJob).toContain('git ls-remote --exit-code --heads origin maint/1.14');
    expect(preflightJob).not.toContain('+refs/heads/maint/1.14:refs/remotes/origin/maint/1.14 || true');
    expect(preflightJob).toContain('elif [ "${ls_remote_status}" -eq 2 ]; then');
    expect(preflightJob).toContain('git update-ref -d refs/remotes/origin/maint/1.14');
    expect(preflightJob).not.toContain('git update-ref -d refs/remotes/origin/maint/1.14 || true');
    expect(preflightJob).toContain(
      'MAINT_REF_PRESENT: ${{ steps.fetch_refs.outputs.maint_ref_present }}'
    );
    expect(preflightJob).toContain('if [ "${MAINT_REF_PRESENT}" = "true" ]; then');
    expect(preflightJob).toContain(
      'git rev-parse --verify refs/remotes/origin/maint/1.14^{commit} >/dev/null'
    );
    expect(preflightJob).toContain('maint_ref_present=false');
    expect(preflightJob).toContain(
      'if [ "${EVENT_REF}" = "refs/heads/maint/1.14" ] && [ "${maint_ref_present}" != "true" ]; then'
    );
    expect(preflightJob).toContain('refs/heads/maint/1.14');
    expect(preflightJob).toContain('--maintenance-ref origin/maint/1.14');
    expect(preflightJob).toContain('--main-ref origin/main --dev-ref origin/dev');
    expect(releaseGateJob).toContain(
      "EXPECTED_BRANCH: ${{ needs.preflight.outputs.maintenance == 'true' && 'maint/1.14' || 'main' }}"
    );
    expect(inspectJob).toContain('EXPECTED_MAINTENANCE: ${{ needs.preflight.outputs.maintenance }}');
    expect(inspectJob).toContain('--maintenance "${EXPECTED_MAINTENANCE}"');
    expect(inspectJob).toContain("make_latest: 'false'");
    expect(dockerJob).toContain("needs.preflight.outputs.maintenance != 'true'");
    expect(publishReleaseJob).toContain('EXPECTED_MAINTENANCE: ${{ needs.preflight.outputs.maintenance }}');
    expect(publishReleaseJob).toContain('--maintenance "${EXPECTED_MAINTENANCE}"');
    expect(publishIndexJob).toContain(
      "maintenance: ${{ needs.preflight.outputs.maintenance == 'true' }}"
    );
  });

  it('enforces explicit historical tag attribution across main and maint/1.14 in release.yml', () => {
    const workflow = parse(readWorkflow('release.yml'));
    const resolveStep = workflow.jobs.preflight.steps.find(
      (step) => step.name === 'Resolve release context'
    );
    expect(resolveStep?.run).toBeDefined();

    const repository = mkdtempSync(path.join(tmpdir(), 'cpamp-release-context-'));
    const git = (args) =>
      execFileSync('git', args, {
        cwd: repository,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }).trim();

    try {
      git(['init', '--quiet', '--initial-branch=main']);
      git(['config', 'user.name', 'CI Test']);
      git(['config', 'user.email', 'ci-test@example.invalid']);
      git(['config', 'commit.gpgsign', 'false']);

      writeFileSync(path.join(repository, 'version.txt'), 'v1.14.11\n');
      git(['add', 'version.txt']);
      git(['commit', '--quiet', '-m', 'pre-fork']);
      const preForkSha = git(['rev-parse', 'HEAD']);

      writeFileSync(path.join(repository, 'version.txt'), 'v1.14.12\n');
      git(['add', 'version.txt']);
      git(['commit', '--quiet', '-m', 'fork-point']);
      const forkSha = git(['rev-parse', 'HEAD']);
      git(['update-ref', 'refs/remotes/origin/main', forkSha]);
      git(['update-ref', 'refs/remotes/origin/maint/1.14', forkSha]);

      const runContextStep = (extraEnv) => {
        const outputFile = path.join(repository, 'github-output.txt');
        writeFileSync(outputFile, '');
        const result = spawnSync('bash', ['-c', resolveStep.run], {
          cwd: repository,
          env: {
            ...process.env,
            GITHUB_OUTPUT: outputFile,
            INPUT_VERSION: '',
            INPUT_MODE: '',
            MAINT_REF_PRESENT: 'true',
            ...extraEnv,
          },
          encoding: 'utf8',
        });
        const outputs = Object.fromEntries(
          readFileSync(outputFile, 'utf8')
            .trim()
            .split(/\r?\n/)
            .filter(Boolean)
            .map((line) => {
              const separator = line.indexOf('=');
              return [line.slice(0, separator), line.slice(separator + 1)];
            })
        );
        return { result, outputs };
      };

      // Copy repo bin/release into temp repo so Resolve release context can import validate-release.mjs
      const binReleaseDir = path.join(repository, 'bin', 'release');
      execFileSync('mkdir', ['-p', binReleaseDir]);
      for (const file of ['validate-release.mjs', 'generate-release-info.mjs', 'update-contract.mjs']) {
        writeFileSync(
          path.join(binReleaseDir, file),
          readFileSync(path.join(repoRoot, 'bin', 'release', file), 'utf8')
        );
      }

      // 1. Same-SHA fork-point (origin/main == origin/maint/1.14 == forkSha): main owns it.
      const sameShaTag = runContextStep({
        EVENT_NAME: 'push',
        EVENT_REF: 'refs/tags/v1.14.12',
        EVENT_REF_NAME: 'v1.14.12',
        RELEASE_SHA: forkSha,
      });
      expect(sameShaTag.result.status).toBe(0);
      expect(sameShaTag.outputs.maintenance).toBe('false');
      expect(sameShaTag.outputs.prerelease).toBe('false');

      // Diverge main (v2) and maint/1.14 (v1.14.13).
      writeFileSync(path.join(repository, 'version.txt'), 'v2.0.0\n');
      git(['add', 'version.txt']);
      git(['commit', '--quiet', '-m', 'main-v2']);
      const mainV2Sha = git(['rev-parse', 'HEAD']);
      git(['update-ref', 'refs/remotes/origin/main', mainV2Sha]);

      git(['checkout', '--quiet', '-b', 'maint/1.14', forkSha]);
      writeFileSync(path.join(repository, 'version.txt'), 'v1.14.13\n');
      git(['add', 'version.txt']);
      git(['commit', '--quiet', '-m', 'maint-13']);
      const maint13Sha = git(['rev-parse', 'HEAD']);
      git(['update-ref', 'refs/remotes/origin/maint/1.14', maint13Sha]);

      // 2. Strictly post-fork maint/1.14 tag -> maintenance=true.
      const postForkMaintTag = runContextStep({
        EVENT_NAME: 'push',
        EVENT_REF: 'refs/tags/v1.14.13',
        EVENT_REF_NAME: 'v1.14.13',
        RELEASE_SHA: maint13Sha,
      });
      expect(postForkMaintTag.result.status).toBe(0);
      expect(postForkMaintTag.outputs.maintenance).toBe('true');

      // 3. Post-fork main tag -> maintenance=false.
      const postForkMainTag = runContextStep({
        EVENT_NAME: 'push',
        EVENT_REF: 'refs/tags/v2.0.0',
        EVENT_REF_NAME: 'v2.0.0',
        RELEASE_SHA: mainV2Sha,
      });
      expect(postForkMainTag.result.status).toBe(0);
      expect(postForkMainTag.outputs.maintenance).toBe('false');

      // 4. Pre-fork and fork-point historical tags after main advanced -> fail closed, never maintenance=true.
      for (const [histTag, histSha] of [
        ['v1.14.11', preForkSha],
        ['v1.14.12', forkSha],
      ]) {
        const histResult = runContextStep({
          EVENT_NAME: 'push',
          EVENT_REF: `refs/tags/${histTag}`,
          EVENT_REF_NAME: histTag,
          RELEASE_SHA: histSha,
        });
        expect(histResult.result.status).not.toBe(0);
        expect(histResult.result.stderr).toContain('pre-fork or fork-point commit on origin/main');
        expect(histResult.outputs.maintenance).toBeUndefined();
      }

      // 5. workflow_dispatch branch attribution and rejection.
      const dispatchMaint = runContextStep({
        EVENT_NAME: 'workflow_dispatch',
        EVENT_REF: 'refs/heads/maint/1.14',
        EVENT_REF_NAME: 'maint/1.14',
        RELEASE_SHA: maint13Sha,
        INPUT_VERSION: 'v1.14.13',
        INPUT_MODE: 'dry-run',
      });
      expect(dispatchMaint.result.status).toBe(0);
      expect(dispatchMaint.outputs.maintenance).toBe('true');

      const dispatchMain = runContextStep({
        EVENT_NAME: 'workflow_dispatch',
        EVENT_REF: 'refs/heads/main',
        EVENT_REF_NAME: 'main',
        RELEASE_SHA: mainV2Sha,
        INPUT_VERSION: 'v2.0.0',
        INPUT_MODE: 'dry-run',
      });
      expect(dispatchMain.result.status).toBe(0);
      expect(dispatchMain.outputs.maintenance).toBe('false');

      const dispatchDev = runContextStep({
        EVENT_NAME: 'workflow_dispatch',
        EVENT_REF: 'refs/heads/dev',
        EVENT_REF_NAME: 'dev',
        RELEASE_SHA: mainV2Sha,
        INPUT_VERSION: 'v2.0.0',
        INPUT_MODE: 'dry-run',
      });
      expect(dispatchDev.result.status).not.toBe(0);
      expect(dispatchDev.result.stderr).toContain('must run from main or maint/1.14');

      // 6. Corrupt or missing origin/maint/1.14 tracking ref when MAINT_REF_PRESENT=true fails closed.
      git(['update-ref', '-d', 'refs/remotes/origin/maint/1.14']);
      const missingMaintRefResult = runContextStep({
        EVENT_NAME: 'push',
        EVENT_REF: 'refs/tags/v1.14.13',
        EVENT_REF_NAME: 'v1.14.13',
        RELEASE_SHA: maint13Sha,
        MAINT_REF_PRESENT: 'true',
      });
      expect(missingMaintRefResult.result.status).not.toBe(0);
      expect(missingMaintRefResult.outputs.maintenance).toBeUndefined();
    } finally {
      rmSync(repository, { recursive: true, force: true });
    }
  });

  it('supports fail-closed v1.14.z maintenance recovery in release-publish-recovery.yml', () => {
    const recoveryText = readWorkflow('release-publish-recovery.yml');
    const recoveryParsed = parse(recoveryText);
    const prepareJob = jobBlock(recoveryText, 'prepare_release');
    const dockerJob = jobBlock(recoveryText, 'build_and_push_docker');
    const publishReleaseJob = jobBlock(recoveryText, 'publish_github_release');
    const publishIndexJob = jobBlock(recoveryText, 'publish_update_index');

    // Job outputs and index wiring.
    expect(recoveryParsed.jobs.prepare_release.outputs.maintenance).toBe(
      '${{ steps.source.outputs.maintenance }}'
    );
    expect(recoveryParsed.jobs.publish_update_index.needs).toEqual([
      'prepare_release',
      'publish_github_release',
    ]);
    expect(recoveryParsed.jobs.publish_update_index.uses).toBe(
      './.github/workflows/update-index-publish.yml'
    );
    expect(recoveryParsed.jobs.publish_update_index.with).toMatchObject({
      maintenance: '${{ needs.prepare_release.outputs.maintenance == \'true\' }}',
    });

    // Fail-closed maint/1.14 ls-remote and active source immutability checks across all recovery jobs.
    for (const jobText of [prepareJob, dockerJob, publishReleaseJob]) {
      expect(jobText).toContain('git ls-remote --exit-code --heads origin maint/1.14');
      expect(jobText).not.toContain('+refs/heads/maint/1.14:refs/remotes/origin/maint/1.14 || true');
      expect(jobText).toContain('git update-ref -d refs/remotes/origin/maint/1.14');
      expect(jobText).not.toContain('git update-ref -d refs/remotes/origin/maint/1.14 || true');
      expect(jobText).toContain('${source_ref}^{commit}');
      expect(jobText).toContain(
        'if [ "${current_source_sha}" != "${GITHUB_SHA}" ] || [ "${current_source_sha}" != "${DISPATCH_SHA}" ]; then'
      );
    }

    // Maintenance vs mainline validation, diffing, and failed-run branch binding.
    expect(prepareJob).toContain('refs/heads/main');
    expect(prepareJob).toContain('refs/heads/maint/1.14');
    expect(prepareJob).toContain('^v1\\.14\\.(0|[1-9][0-9]*)$');
    expect(prepareJob).toContain('git diff --quiet "${release_sha}" origin/maint/1.14 -- "${release_path}"');
    expect(prepareJob).toContain('--maintenance-ref origin/maint/1.14');
    expect(prepareJob).toContain('--main-ref "${release_sha}"');
    expect(prepareJob).toContain('--dev-ref "${release_dev_sha}"');
    expect(prepareJob).toContain('expected_branch=main');
    expect(prepareJob).toContain('expected_branch=maint/1.14');
    expect(prepareJob).toContain('[ "${run_head_branch}" = "${expected_branch}" ]');
    expect(prepareJob).toContain('pre-fork or fork-point releases must recover from main');
    expect(prepareJob).toContain("make_latest: 'false'");
    expect(prepareJob).toContain('--maintenance "${EXPECTED_MAINTENANCE}"');

    // Docker isolation: no :latest / :slim / :full and no DockerHub overview overwrite in maintenance.
    expect(dockerJob).toContain('flavor: |\n            latest=false');
    expect(dockerJob).not.toContain(':slim');
    expect(dockerJob).not.toContain(':full');
    expect(dockerJob).toContain("needs.prepare_release.outputs.maintenance != 'true'");

    // Final GitHub Release verification and publish_update_index wiring.
    expect(publishReleaseJob).toContain('make_latest: "false"');
    expect(publishReleaseJob).toContain('--maintenance "${EXPECTED_MAINTENANCE}"');
    expect(publishIndexJob).toContain(
      "maintenance: ${{ needs.prepare_release.outputs.maintenance == 'true' }}"
    );

    // Execute the actual authorization guard step against valid and invalid dispatch inputs.
    const authStep = recoveryParsed.jobs.prepare_release.steps[0];
    const runAuthStep = (extraEnv) =>
      spawnSync('bash', ['-c', authStep.run], {
        env: {
          ...process.env,
          CONFIRM_PUBLISH: 'true',
          FAILED_RUN_ID: '12345',
          ARTIFACT_ID: '67890',
          ...extraEnv,
        },
        encoding: 'utf8',
      });

    expect(
      runAuthStep({ EVENT_REF: 'refs/heads/main', RELEASE_TAG: 'v2.0.0-rc.1' }).status
    ).toBe(0);
    expect(
      runAuthStep({ EVENT_REF: 'refs/heads/maint/1.14', RELEASE_TAG: 'v1.14.13' }).status
    ).toBe(0);

    for (const [badRef, badTag, expectedStderr] of [
      ['refs/heads/dev', 'v1.14.13', 'must be dispatched from main or maint/1.14'],
      ['refs/heads/release/v1.14.13', 'v1.14.13', 'must be dispatched from main or maint/1.14'],
      ['refs/heads/maint/1.14', 'v1.15.0', 'canonical stable v1.14.z tags'],
      ['refs/heads/maint/1.14', 'v2.0.0', 'canonical stable v1.14.z tags'],
      ['refs/heads/maint/1.14', 'v1.14.13-rc.1', 'canonical stable v1.14.z tags'],
    ]) {
      const result = runAuthStep({ EVENT_REF: badRef, RELEASE_TAG: badTag });
      expect(result.status).not.toBe(0);
      expect(result.stderr).toContain(expectedStderr);
    }
  });

  it('wires fail-closed /releases/latest preservation across all 8 non-draft maintenance release checks (T03, T04, T08)', () => {
    const releaseWorkflow = parse(readWorkflow('release.yml'));
    const recoveryWorkflow = parse(readWorkflow('release-publish-recovery.yml'));

    const findStep = (workflow, jobName, stepName) => {
      const job = workflow.jobs[jobName];
      const step = job?.steps?.find((candidate) => candidate.name === stepName);
      expect(step, `Missing step ${jobName} -> ${stepName}`).toBeDefined();
      return { job, step };
    };

    const nonDraftChecks = [
      {
        label: 'release.yml inspect_github_release -> Resolve GitHub Release state',
        ...findStep(releaseWorkflow, 'inspect_github_release', 'Resolve GitHub Release state'),
        expectedGuard:
          '[ "${EXPECTED_MAINTENANCE}" = "true" ] && [ "${verification_mode}" = "artifact" ]',
      },
      {
        label: 'release.yml inspect_github_release -> Verify completed mutable Release upload',
        ...findStep(
          releaseWorkflow,
          'inspect_github_release',
          'Verify completed mutable Release upload'
        ),
        expectedGuard: '[ "${EXPECTED_MAINTENANCE}" = "true" ]',
      },
      {
        label: 'release.yml publish_github_release -> Verify reused published maintenance GitHub Release',
        ...findStep(
          releaseWorkflow,
          'publish_github_release',
          'Verify reused published maintenance GitHub Release'
        ),
        expectedGuard: '[ "${EXPECTED_MAINTENANCE}" = "true" ]',
      },
      {
        label: 'release.yml publish_github_release -> Publish verified draft GitHub Release',
        ...findStep(
          releaseWorkflow,
          'publish_github_release',
          'Publish verified draft GitHub Release'
        ),
        expectedGuard: '[ "${EXPECTED_MAINTENANCE}" = "true" ]',
        afterSubstring: '--request PATCH',
      },
      {
        label: 'release.yml publish_github_release -> Verify existing published GitHub Release',
        ...findStep(
          releaseWorkflow,
          'publish_github_release',
          'Verify existing published GitHub Release'
        ),
        expectedGuard: '[ "${EXPECTED_MAINTENANCE}" = "true" ]',
      },
      {
        label: 'release-publish-recovery.yml prepare_release -> Resolve existing GitHub Release state',
        ...findStep(recoveryWorkflow, 'prepare_release', 'Resolve existing GitHub Release state'),
        expectedGuard:
          '[ "${EXPECTED_MAINTENANCE}" = "true" ] && [ "${verification_mode}" = "artifact" ]',
      },
      {
        label: 'release-publish-recovery.yml prepare_release -> Verify prepared GitHub Release state',
        ...findStep(recoveryWorkflow, 'prepare_release', 'Verify prepared GitHub Release state'),
        expectedGuard:
          '[ "${EXPECTED_MAINTENANCE}" = "true" ] && [ "${verification_mode}" = "artifact" ]',
      },
      {
        label:
          'release-publish-recovery.yml publish_github_release -> Verify final GitHub Release and exact asset digests',
        ...findStep(
          recoveryWorkflow,
          'publish_github_release',
          'Verify final GitHub Release and exact asset digests'
        ),
        expectedGuard: '[ "${EXPECTED_MAINTENANCE}" = "true" ]',
      },
    ];

    for (const { label, job, step, expectedGuard, afterSubstring } of nonDraftChecks) {
      const combinedEnv = { ...(job.env || {}), ...(step.env || {}) };
      expect(step.env?.GITHUB_TOKEN, `${label} GITHUB_TOKEN`).toBe('${{ secrets.GITHUB_TOKEN }}');
      expect(step.env?.GITHUB_API_URL, `${label} GITHUB_API_URL`).toBe('${{ github.api_url }}');
      expect(step.env?.GITHUB_REPOSITORY, `${label} GITHUB_REPOSITORY`).toBe(
        '${{ github.repository }}'
      );
      expect(combinedEnv.PRE_LATEST_STATE, `${label} PRE_LATEST_STATE`).toMatch(
        /pre_latest_state/
      );
      expect(combinedEnv.PRE_LATEST_TAG, `${label} PRE_LATEST_TAG`).toMatch(/pre_latest_tag/);
      expect(combinedEnv.PRE_LATEST_ID, `${label} PRE_LATEST_ID`).toMatch(/pre_latest_id/);
      expect(step.run, `${label} guard`).toContain(expectedGuard);
      expect(step.run, `${label} /releases/latest`).toContain(
        '"${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/releases/latest"'
      );
      expect(step.run, `${label} --expected-latest-state`).toContain(
        '--expected-latest-state "${PRE_LATEST_STATE}"'
      );
      expect(step.run, `${label} --latest-release-json`).toContain(
        'verify_args+=(--latest-release-json "${latest_release_json}")'
      );
      expect(step.run, `${label} --expected-latest-tag`).toContain(
        '--expected-latest-tag "${PRE_LATEST_TAG}"'
      );
      expect(step.run, `${label} --expected-latest-id`).toContain(
        '--expected-latest-id "${PRE_LATEST_ID}"'
      );
      expect(step.run, `${label} should not use legacy --allow-no-latest-release`).not.toContain(
        '--allow-no-latest-release'
      );
      expect(step.run, `${label} fail closed`).toMatch(
        /\*\)\s*\n\s*echo "GitHub Latest Release lookup failed with HTTP \$\{latest_code\}\." >&2\s*\n\s*exit 1/
      );
      if (afterSubstring) {
        const patchOffset = step.run.indexOf(afterSubstring);
        const latestOffset = step.run.indexOf('/releases/latest');
        expect(patchOffset, `${label} missing ${afterSubstring}`).toBeGreaterThanOrEqual(0);
        expect(latestOffset, `${label} /releases/latest must run post-PATCH`).toBeGreaterThan(
          patchOffset
        );
      }
    }

    // Execute the actual "Verify existing published GitHub Release" step against mock curl responses.
    const verifyExistingStep = nonDraftChecks[4].step;
    const workDir = mkdtempSync(path.join(tmpdir(), 'cpamp-latest-step-'));
    try {
      const binReleaseDir = path.join(workDir, 'bin', 'release');
      mkdirSync(binReleaseDir, { recursive: true });
      for (const file of readdirSync(path.join(repoRoot, 'bin', 'release'))) {
        if (file.endsWith('.mjs')) {
          writeFileSync(
            path.join(binReleaseDir, file),
            readFileSync(path.join(repoRoot, 'bin', 'release', file), 'utf8')
          );
        }
      }
      const mockBinDir = path.join(workDir, 'mock-bin');
      const runnerTemp = path.join(workDir, 'runner-temp');
      const distReleaseDir = path.join(workDir, 'dist', 'release');
      const nativeDir = path.join(distReleaseDir, 'native');
      mkdirSync(mockBinDir, { recursive: true });
      mkdirSync(runnerTemp, { recursive: true });
      mkdirSync(nativeDir, { recursive: true });

      const createPayload = (tag) => {
        for (const entry of readdirSync(distReleaseDir)) {
          rmSync(path.join(distReleaseDir, entry), { recursive: true, force: true });
        }
        mkdirSync(nativeDir, { recursive: true });
        for (const assetName of expectedReleaseAssetNames(tag)) {
          const targetPath = ['management.html', 'release-info.json'].includes(assetName)
            ? path.join(distReleaseDir, assetName)
            : path.join(nativeDir, assetName);
          if (assetName === 'release-info.json') {
            const info = generateReleaseInfo(
              tag,
              'a'.repeat(40),
              `<!-- cpamp-update\n${JSON.stringify({
                summary: { zh: '更新', en: 'Update' },
                update: {
                  breaking: false,
                  migration_required: false,
                  minimum_direct_upgrade_version: null,
                  upgrade_guide_url: `https://github.com/seakee/CPA-Manager-Plus/releases/tag/${tag}`,
                },
                compatibility: { minimum_cpa_version: null },
              })}\n-->`
            );
            writeFileSync(targetPath, JSON.stringify(info));
          } else {
            writeFileSync(targetPath, `${assetName}\n`);
          }
        }
        writeFileSync(path.join(distReleaseDir, 'release-notes.md'), '# Release\n');
        return buildExpectedReleaseAssets(distReleaseDir, tag).map(({ name, size, digest }) => ({
          name,
          size,
          digest,
          state: 'uploaded',
        }));
      };

      const mockCurlPath = path.join(mockBinDir, 'curl');
      writeFileSync(
        mockCurlPath,
        `#!/usr/bin/env node
import { appendFileSync, writeFileSync } from 'node:fs';
const args = process.argv.slice(2);
let outputPath = '';
for (let i = 0; i < args.length; i += 1) {
  if (args[i] === '--output') outputPath = args[i + 1];
}
const url = args[args.length - 1] || '';
if (process.env.MOCK_CURL_LOG) appendFileSync(process.env.MOCK_CURL_LOG, url + '\\n');
if (url.endsWith('/releases/latest')) {
  const exitCode = Number(process.env.MOCK_LATEST_CURL_EXIT || '0');
  if (exitCode !== 0) process.exit(exitCode);
  writeFileSync(outputPath, process.env.MOCK_LATEST_BODY || '');
  process.stdout.write(process.env.MOCK_LATEST_STATUS || '200');
} else {
  writeFileSync(outputPath, process.env.MOCK_RELEASE_BODY || '');
  process.stdout.write('200');
}
`
      );
      chmodSync(mockCurlPath, 0o755);

      const maintTag = 'v1.14.13';
      const maintAssets = createPayload(maintTag);
      const maintRelease = {
        id: 11413,
        tag_name: maintTag,
        draft: false,
        prerelease: false,
        immutable: true,
        published_at: '2026-08-12T00:00:00Z',
        body: '# Release\n',
        assets: maintAssets,
      };

      const runStep = (extraEnv) => {
        const curlLog = path.join(workDir, 'curl.log');
        writeFileSync(curlLog, '');
        const result = spawnSync('bash', ['-c', verifyExistingStep.run], {
          cwd: workDir,
          env: {
            ...process.env,
            PATH: `${mockBinDir}:${process.env.PATH}`,
            RUNNER_TEMP: runnerTemp,
            GITHUB_TOKEN: 'test-token',
            GITHUB_API_URL: 'https://api.github.example',
            GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
            RELEASE_TAG: maintTag,
            RELEASE_ID: '11413',
            EXPECTED_PRERELEASE: 'false',
            EXPECTED_MAINTENANCE: 'true',
            PRE_LATEST_STATE: 'present',
            PRE_LATEST_TAG: 'v2.0.0',
            PRE_LATEST_ID: '100',
            MOCK_CURL_LOG: curlLog,
            MOCK_RELEASE_BODY: JSON.stringify(maintRelease),
            ...extraEnv,
          },
          encoding: 'utf8',
        });
        return { result, urls: readFileSync(curlLog, 'utf8').trim().split('\n').filter(Boolean) };
      };

      // 1. Frozen Latest preserved (HTTP 200 matching v2.0.0 id=100) -> pass
      const valid200 = runStep({
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 100, tag_name: 'v2.0.0' }),
      });
      expect(valid200.result.status, valid200.result.stderr).toBe(0);
      expect(valid200.result.stdout).toContain('v1.14.13 has 9/9 checked assets');
      expect(valid200.urls).toContain('https://api.github.example/repos/cpamp-hq/cpamp/releases/latest');

      // 2. T03: Pre-run Latest existed -> Latest disappears (HTTP 404) -> fail closed immediately
      const disappeared404 = runStep({
        MOCK_LATEST_STATUS: '404',
        MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(disappeared404.result.status).not.toBe(0);
      expect(disappeared404.result.stderr).toContain('GitHub Latest Release disappeared');

      // 3. T04: Pre-run Latest existed (v2.0.0, id=100) -> Latest drifts to v1.14.12 (id=90) -> fail closed
      const drifted200 = runStep({
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 90, tag_name: 'v1.14.12' }),
      });
      expect(drifted200.result.status).not.toBe(0);
      expect(drifted200.result.stderr).toContain('GitHub Latest Release drifted');

      // 4. Pre-run Latest was genuinely absent -> observed HTTP 404 passes cleanly via --expected-latest-state absent
      const validAbsent404 = runStep({
        PRE_LATEST_STATE: 'absent',
        PRE_LATEST_TAG: '',
        PRE_LATEST_ID: '',
        MOCK_LATEST_STATUS: '404',
        MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(validAbsent404.result.status, validAbsent404.result.stderr).toBe(0);
      expect(validAbsent404.result.stdout).toContain('v1.14.13 has 9/9 checked assets');

      // 4b. P2-01: Pre-run Latest was absent -> Latest transitioned to present (other release!) -> fail closed
      for (const otherRelease of [
        { id: 200, tag_name: 'v2.0.0' },
        { id: 90, tag_name: 'v1.14.12' },
        { id: 11413, tag_name: maintTag },
      ]) {
        const absentToPresent = runStep({
          PRE_LATEST_STATE: 'absent',
          PRE_LATEST_TAG: '',
          PRE_LATEST_ID: '',
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify(otherRelease),
        });
        expect(absentToPresent.result.status).not.toBe(0);
        expect(absentToPresent.result.stderr).toContain(
          'GitHub Latest release transitioned from absent to present'
        );
      }
      for (const badPreEnv of [
        { PRE_LATEST_STATE: '', PRE_LATEST_TAG: '', PRE_LATEST_ID: '' },
        { PRE_LATEST_STATE: 'unknown', PRE_LATEST_TAG: '', PRE_LATEST_ID: '' },
        { PRE_LATEST_STATE: 'present', PRE_LATEST_TAG: '', PRE_LATEST_ID: '100' },
        { PRE_LATEST_STATE: 'present', PRE_LATEST_TAG: 'v2.0.0', PRE_LATEST_ID: '0' },
        { PRE_LATEST_STATE: 'absent', PRE_LATEST_TAG: 'v2.0.0', PRE_LATEST_ID: '' },
      ]) {
        const badPreResult = runStep({
          ...badPreEnv,
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify({ id: 100, tag_name: 'v2.0.0' }),
        });
        expect(badPreResult.result.status).not.toBe(0);
      }

      // 6. Matching maintenance release or malformed error payload on HTTP 200 -> fail closed
      for (const badBody of [
        JSON.stringify({ id: 100, tag_name: maintTag }),
        JSON.stringify({ id: 11413, tag_name: 'v2.0.0' }),
        JSON.stringify({ message: 'API rate limit exceeded' }),
        '{}',
      ]) {
        const failed = runStep({ MOCK_LATEST_STATUS: '200', MOCK_LATEST_BODY: badBody });
        expect(failed.result.status).not.toBe(0);
      }

      // 7. Non-200/404 HTTP status (403, 500, 502) and curl network failure -> fail closed
      for (const badStatus of ['403', '500', '502']) {
        const failed = runStep({
          MOCK_LATEST_STATUS: badStatus,
          MOCK_LATEST_BODY: JSON.stringify({ message: 'error' }),
        });
        expect(failed.result.status).not.toBe(0);
        expect(failed.result.stderr).toContain(`HTTP ${badStatus}`);
      }
      const networkFail = runStep({ MOCK_LATEST_CURL_EXIT: '7' });
      expect(networkFail.result.status).not.toBe(0);

      // 8. T08: Mainline release (EXPECTED_MAINTENANCE=false) skips /releases/latest lookup
      const mainlineTag = 'v1.14.12';
      const mainlineAssets = createPayload(mainlineTag);
      const mainlineRelease = {
        ...maintRelease,
        id: 11412,
        tag_name: mainlineTag,
        assets: mainlineAssets,
      };
      const mainlineRun = runStep({
        RELEASE_TAG: mainlineTag,
        RELEASE_ID: '11412',
        EXPECTED_MAINTENANCE: 'false',
        PRE_LATEST_STATE: '',
        PRE_LATEST_TAG: '',
        PRE_LATEST_ID: '',
        MOCK_RELEASE_BODY: JSON.stringify(mainlineRelease),
      });
      expect(mainlineRun.result.status, mainlineRun.result.stderr).toBe(0);
      expect(mainlineRun.result.stdout).toContain('v1.14.12 has 9/9 checked assets');
      expect(mainlineRun.urls).not.toContain(
        'https://api.github.example/repos/cpamp-hq/cpamp/releases/latest'
      );
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 20_000);

  it('blocks post-GA v1/main recovery before external writes and freezes pre-run Latest state (T01, T02, T03, T08)', () => {
    const releaseWorkflow = parse(readWorkflow('release.yml'));
    const recoveryWorkflow = parse(readWorkflow('release-publish-recovery.yml'));

    // Job outputs propagate frozen pre-run Latest state from preflight / prepare_release.
    for (const [label, outputs] of [
      ['release.yml preflight', releaseWorkflow.jobs.preflight.outputs],
      ['release-publish-recovery.yml prepare_release', recoveryWorkflow.jobs.prepare_release.outputs],
    ]) {
      expect(outputs.pre_latest_state, `${label} pre_latest_state`).toBe(
        '${{ steps.latest_guard.outputs.pre_latest_state }}'
      );
      expect(outputs.pre_latest_tag, `${label} pre_latest_tag`).toBe(
        '${{ steps.latest_guard.outputs.pre_latest_tag }}'
      );
      expect(outputs.pre_latest_id, `${label} pre_latest_id`).toBe(
        '${{ steps.latest_guard.outputs.pre_latest_id }}'
      );
    }

    // T02: Post-GA fence runs strictly before any artifact/release/Docker/DockerHub external write,
    // and every downstream job depends on prepare_release succeeding.
    const prepareSteps = recoveryWorkflow.jobs.prepare_release.steps;
    const fenceIdx = prepareSteps.findIndex(
      (step) => step.name === 'Enforce post-GA v2 fence and freeze pre-run Latest release'
    );
    const artifactIdx = prepareSteps.findIndex(
      (step) => step.name === 'Download and verify the exact release artifact'
    );
    const resolveReleaseIdx = prepareSteps.findIndex(
      (step) => step.name === 'Resolve existing GitHub Release state'
    );
    const uploadReleaseIdx = prepareSteps.findIndex(
      (step) => step.name === 'Create or update only the missing Release assets'
    );
    expect(fenceIdx).toBeGreaterThan(0);
    expect(fenceIdx).toBeLessThan(artifactIdx);
    expect(fenceIdx).toBeLessThan(resolveReleaseIdx);
    expect(fenceIdx).toBeLessThan(uploadReleaseIdx);
    for (const step of prepareSteps.slice(0, fenceIdx + 1)) {
      expect(step.uses || '').not.toContain('action-gh-release');
      expect(step.uses || '').not.toContain('docker/build-push-action');
      expect(step.uses || '').not.toContain('dockerhub-description');
      expect(step.run || '').not.toMatch(/--request\s+(?:POST|PATCH|PUT|DELETE)/);
    }
    expect(recoveryWorkflow.jobs.build_and_push_docker.needs).toBe('prepare_release');
    expect(recoveryWorkflow.jobs.build_and_push_docker.if).toBe(
      "needs.prepare_release.result == 'success'"
    );
    expect(recoveryWorkflow.jobs.publish_github_release.needs).toEqual([
      'prepare_release',
      'build_and_push_docker',
    ]);
    expect(recoveryWorkflow.jobs.publish_github_release.if).toBe(
      "needs.prepare_release.result == 'success' && needs.build_and_push_docker.result == 'success'"
    );
    expect(recoveryWorkflow.jobs.publish_update_index.needs).toEqual([
      'prepare_release',
      'publish_github_release',
    ]);
    expect(recoveryWorkflow.jobs.notify_telegram.needs).toEqual([
      'prepare_release',
      'publish_github_release',
      'publish_update_index',
    ]);

    const recoveryFenceStep = prepareSteps[fenceIdx];
    const releaseFreezeStep = releaseWorkflow.jobs.preflight.steps.find(
      (step) => step.name === 'Freeze pre-run GitHub Latest release'
    );
    expect(releaseFreezeStep?.run).toBeDefined();

    const workDir = mkdtempSync(path.join(tmpdir(), 'cpamp-v2-fence-step-'));
    try {
      const binReleaseDir = path.join(workDir, 'bin', 'release');
      mkdirSync(binReleaseDir, { recursive: true });
      for (const file of readdirSync(path.join(repoRoot, 'bin', 'release'))) {
        if (file.endsWith('.mjs')) {
          writeFileSync(
            path.join(binReleaseDir, file),
            readFileSync(path.join(repoRoot, 'bin', 'release', file), 'utf8')
          );
        }
      }
      const mockBinDir = path.join(workDir, 'mock-bin');
      const runnerTemp = path.join(workDir, 'runner-temp');
      mkdirSync(mockBinDir, { recursive: true });
      mkdirSync(runnerTemp, { recursive: true });

      const mockCurlPath = path.join(mockBinDir, 'curl');
      writeFileSync(
        mockCurlPath,
        `#!/usr/bin/env node
import { appendFileSync, writeFileSync } from 'node:fs';
const args = process.argv.slice(2);
let outputPath = '';
let method = 'GET';
for (let i = 0; i < args.length; i += 1) {
  if (args[i] === '--output') outputPath = args[i + 1];
  if (args[i] === '--request') method = args[i + 1];
}
const url = args[args.length - 1] || '';
if (process.env.MOCK_CURL_LOG) appendFileSync(process.env.MOCK_CURL_LOG, method + ' ' + url + '\\n');
if (url.endsWith('/releases/latest')) {
  const exitCode = Number(process.env.MOCK_LATEST_CURL_EXIT || '0');
  if (exitCode !== 0) process.exit(exitCode);
  writeFileSync(outputPath, process.env.MOCK_LATEST_BODY || '');
  process.stdout.write(process.env.MOCK_LATEST_STATUS || '200');
} else if (url.includes('/git/ref/heads/update-channel')) {
  const exitCode = Number(process.env.MOCK_REF_CURL_EXIT || '0');
  if (exitCode !== 0) process.exit(exitCode);
  const status = process.env.MOCK_UPDATE_CHANNEL_REF_STATUS || '404';
  const defaultBody =
    status === '200'
      ? JSON.stringify({
          ref: 'refs/heads/update-channel',
          object: { sha: 'b'.repeat(40) },
        })
      : JSON.stringify({ message: 'Not Found' });
  writeFileSync(outputPath, process.env.MOCK_UPDATE_CHANNEL_REF_BODY || defaultBody);
  process.stdout.write(status);
} else if (url.includes('/contents/')) {
  const exitCode = Number(process.env.MOCK_CONTENTS_CURL_EXIT || '0');
  if (exitCode !== 0) process.exit(exitCode);
  const fileName = new URL(url).pathname.split('/contents/')[1];
  const files = JSON.parse(process.env.MOCK_UPDATE_CHANNEL_FILES || '{}');
  const entry = files[fileName];
  if (!entry) {
    writeFileSync(outputPath, JSON.stringify({ message: 'Not Found' }));
    process.stdout.write('404');
  } else if (entry.rawBody !== undefined) {
    writeFileSync(outputPath, entry.rawBody);
    process.stdout.write(String(entry.status || '200'));
  } else {
    const rawText = entry.content ?? '';
    const payload = {
      type: entry.type ?? 'file',
      encoding: entry.encoding ?? 'base64',
      size: entry.size ?? Buffer.byteLength(rawText),
      sha: entry.sha ?? 'c'.repeat(40),
      content: entry.rawContent ?? Buffer.from(rawText).toString('base64'),
    };
    writeFileSync(outputPath, JSON.stringify(payload));
    process.stdout.write(String(entry.status || '200'));
  }
} else if (url.includes('/git/blobs/')) {
  const blobSha = url.split('/git/blobs/')[1];
  const blobs = JSON.parse(process.env.MOCK_UPDATE_CHANNEL_BLOBS || '{}');
  const entry = blobs[blobSha];
  if (!entry) {
    writeFileSync(outputPath, JSON.stringify({ message: 'Not Found' }));
    process.stdout.write('404');
  } else {
    writeFileSync(outputPath, entry.body ?? '');
    process.stdout.write(String(entry.status || '200'));
  }
} else if (url.includes('/releases?')) {
  const exitCode = Number(process.env.MOCK_RELEASES_CURL_EXIT || '0');
  if (exitCode !== 0) process.exit(exitCode);
  const pageMatch = url.match(/[?&]page=(\\d+)/);
  const page = pageMatch ? pageMatch[1] : '1';
  const pages = JSON.parse(process.env.MOCK_RELEASES_PAGES || '{}');
  const entry = pages[page] || { status: process.env.MOCK_RELEASES_STATUS || '200', body: [] };
  writeFileSync(outputPath, typeof entry.body === 'string' ? entry.body : JSON.stringify(entry.body));
  process.stdout.write(String(entry.status || '200'));
} else {
  process.stdout.write('500');
}
`
      );
      chmodSync(mockCurlPath, 0o755);

      const runGuardStep = (step, extraEnv) => {
        const outputFile = path.join(workDir, 'github-output.txt');
        const curlLog = path.join(workDir, 'curl.log');
        writeFileSync(outputFile, '');
        writeFileSync(curlLog, '');
        const result = spawnSync('bash', ['-c', step.run], {
          cwd: workDir,
          env: {
            ...process.env,
            PATH: `${mockBinDir}:${process.env.PATH}`,
            RUNNER_TEMP: runnerTemp,
            GITHUB_OUTPUT: outputFile,
            GITHUB_TOKEN: 'test-token',
            GITHUB_API_URL: 'https://api.github.example',
            GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
            RELEASE_TAG: 'v1.14.13',
            MOCK_CURL_LOG: curlLog,
            ...extraEnv,
          },
          encoding: 'utf8',
        });
        const outputs = Object.fromEntries(
          readFileSync(outputFile, 'utf8')
            .split(/\r?\n/)
            .filter(Boolean)
            .map((line) => {
              const separator = line.indexOf('=');
              return [line.slice(0, separator), line.slice(separator + 1)];
            })
        );
        const calls = readFileSync(curlLog, 'utf8').trim().split('\n').filter(Boolean);
        return { result, outputs, calls };
      };

      // T01 / P1-01: Post-GA v1/main recovery rejected in prepare_release (page 1 v2.0.0)
      const postGaPage1 = runGuardStep(recoveryFenceStep, {
        MAINTENANCE: 'false',
        RELEASE_TAG: 'v1.14.12',
        MOCK_RELEASES_PAGES: JSON.stringify({
          1: {
            status: '200',
            body: [
              { id: 200, tag_name: 'v2.0.0', draft: false, prerelease: false },
              { id: 114, tag_name: 'v1.14.12', draft: false, prerelease: false },
            ],
          },
        }),
      });
      expect(postGaPage1.result.status).not.toBe(0);
      expect(postGaPage1.result.stderr).toContain(
        'Post-GA v1 recovery on refs/heads/main is blocked once a v2 stable release is published; use refs/heads/maint/1.14 for v1.14.z maintenance recovery.'
      );
      expect(postGaPage1.calls).toEqual([
        'GET https://api.github.example/repos/cpamp-hq/cpamp/git/ref/heads/update-channel',
        'GET https://api.github.example/repos/cpamp-hq/cpamp/releases?per_page=100&page=1',
      ]);

      // P1-01: Each of the 3 durable update-channel evidences independently blocks v1/main recovery
      // BEFORE any artifact download, GitHub Release, Docker, or DockerHub write.
      const cleanReleasesPages = JSON.stringify({
        1: {
          status: '200',
          body: [{ id: 114, tag_name: 'v1.14.12', draft: false, prerelease: false }],
        },
      });
      for (const [label, channelFiles] of [
        ['update-channel:stable-version.txt=v2.0.0', { 'stable-version.txt': { content: 'v2.0.0\n' } }],
        [
          'update-channel:release-catalog.json v2.0.0',
          { 'release-catalog.json': { content: JSON.stringify({ 'v2.0.0': {} }) } },
        ],
        [
          'update-channel:withdrawn.json v2.0.0',
          { 'withdrawn.json': { content: JSON.stringify(['v2.0.0']) } },
        ],
      ]) {
        const blocked = runGuardStep(recoveryFenceStep, {
          MAINTENANCE: 'false',
          RELEASE_TAG: 'v1.14.12',
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify(channelFiles),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        });
        expect(blocked.result.status, label).not.toBe(0);
        expect(blocked.result.stderr, label).toContain(
          'Post-GA v1 recovery on refs/heads/main is blocked once v2 GA evidence exists'
        );
      }

      // P1-01: Large (>1MB) release-catalog.json falls back cleanly via git/blobs and still blocks.
      const blobSha = 'd'.repeat(40);
      const largeCatalogBlocked = runGuardStep(recoveryFenceStep, {
        MAINTENANCE: 'false',
        RELEASE_TAG: 'v1.14.12',
        MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
        MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
          'release-catalog.json': {
            type: 'file',
            encoding: 'none',
            size: 1500000,
            sha: blobSha,
            rawContent: '',
          },
        }),
        MOCK_UPDATE_CHANNEL_BLOBS: JSON.stringify({
          [blobSha]: { status: '200', body: JSON.stringify({ 'v2.0.0': {} }) },
        }),
        MOCK_RELEASES_PAGES: cleanReleasesPages,
      });
      expect(largeCatalogBlocked.result.status).not.toBe(0);
      expect(largeCatalogBlocked.result.stderr).toContain(
        'update-channel:release-catalog.json=v2.0.0'
      );

      // T01: Paginated detection (100 v1 releases on page 1, published v2.0.0 on page 2)
      const page1Hundred = Array.from({ length: 100 }, (_, i) => ({
        id: i + 1,
        tag_name: `v1.13.${i}`,
        draft: false,
        prerelease: false,
      }));
      const postGaPage2 = runGuardStep(recoveryFenceStep, {
        MAINTENANCE: 'false',
        RELEASE_TAG: 'v1.14.12',
        MOCK_RELEASES_PAGES: JSON.stringify({
          1: { status: '200', body: page1Hundred },
          2: {
            status: '200',
            body: [{ id: 2000, tag_name: 'v2.0.0', draft: false, prerelease: false }],
          },
        }),
      });
      expect(postGaPage2.result.status).not.toBe(0);
      expect(postGaPage2.result.stderr).toContain('Post-GA v1 recovery on refs/heads/main is blocked');
      expect(postGaPage2.calls).toHaveLength(3);

      // T01 / P1-01: Fail closed on HTTP errors, network failures, and malformed JSON/content
      for (const badStatus of ['403', '500', '502']) {
        const errReleases = runGuardStep(recoveryFenceStep, {
          MAINTENANCE: 'false',
          RELEASE_TAG: 'v1.14.12',
          MOCK_RELEASES_PAGES: JSON.stringify({
            1: { status: badStatus, body: { message: 'error' } },
          }),
        });
        expect(errReleases.result.status).not.toBe(0);

        const errRef = runGuardStep(recoveryFenceStep, {
          MAINTENANCE: 'false',
          RELEASE_TAG: 'v1.14.12',
          MOCK_UPDATE_CHANNEL_REF_STATUS: badStatus,
          MOCK_UPDATE_CHANNEL_REF_BODY: JSON.stringify({ message: 'error' }),
        });
        expect(errRef.result.status).not.toBe(0);

        const errFile = runGuardStep(recoveryFenceStep, {
          MAINTENANCE: 'false',
          RELEASE_TAG: 'v1.14.12',
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'stable-version.txt': { status: badStatus, rawBody: JSON.stringify({ message: 'error' }) },
          }),
        });
        expect(errFile.result.status).not.toBe(0);
      }
      for (const badChannelEnv of [
        { MOCK_RELEASES_CURL_EXIT: '7' },
        { MOCK_REF_CURL_EXIT: '7' },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_CONTENTS_CURL_EXIT: '7',
        },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'release-catalog.json': { content: '{bad-json' },
          }),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'release-catalog.json': { content: 'null' },
          }),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'withdrawn.json': { content: '{}' },
          }),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'stable-version.txt': { content: 'invalid\n' },
          }),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        },
        {
          MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
          MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
            'release-catalog.json': { type: 'symlink', content: '' },
          }),
          MOCK_RELEASES_PAGES: cleanReleasesPages,
        },
      ]) {
        const badRun = runGuardStep(recoveryFenceStep, {
          MAINTENANCE: 'false',
          RELEASE_TAG: 'v1.14.12',
          ...badChannelEnv,
        });
        expect(badRun.result.status).not.toBe(0);
      }

      // T08: Pre-GA main recovery passes cleanly when only v1 stable, v2 prerelease, or v2 draft exist
      // across both /releases and update-channel.
      const preGaMainRecovery = runGuardStep(recoveryFenceStep, {
        MAINTENANCE: 'false',
        RELEASE_TAG: 'v1.14.12',
        MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
        MOCK_UPDATE_CHANNEL_FILES: JSON.stringify({
          'stable-version.txt': { content: 'v1.14.11\n' },
          'release-catalog.json': { content: JSON.stringify({ 'v2.0.0-beta.5': {} }) },
          'withdrawn.json': { content: JSON.stringify(['v2.0.0-beta.4']) },
        }),
        MOCK_RELEASES_PAGES: JSON.stringify({
          1: {
            status: '200',
            body: [
              { id: 1, tag_name: 'v1.14.11', draft: false, prerelease: false },
              { id: 2, tag_name: 'v2.0.0-beta.5', draft: false, prerelease: true },
              { id: 3, tag_name: 'v2.0.0', draft: true, prerelease: false },
            ],
          },
        }),
      });
      expect(preGaMainRecovery.result.status, preGaMainRecovery.result.stderr).toBe(0);
      expect(preGaMainRecovery.outputs).toEqual({
        pre_latest_state: '',
        pre_latest_tag: '',
        pre_latest_id: '',
      });

      // Pre-run Latest freezing in BOTH release.yml and release-publish-recovery.yml (maintenance=true)
      for (const [label, step] of [
        ['release.yml preflight', releaseFreezeStep],
        ['release-publish-recovery.yml prepare_release', recoveryFenceStep],
      ]) {
        const present = runGuardStep(step, {
          MAINTENANCE: 'true',
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify({ id: 100, tag_name: 'v2.0.0', draft: false }),
        });
        expect(present.result.status, `${label}: ${present.result.stderr}`).toBe(0);
        expect(present.outputs).toEqual({
          pre_latest_state: 'present',
          pre_latest_tag: 'v2.0.0',
          pre_latest_id: '100',
        });

        // Target tag already Latest -> fail closed
        const alreadyTarget = runGuardStep(step, {
          MAINTENANCE: 'true',
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify({ id: 11413, tag_name: 'v1.14.13' }),
        });
        expect(alreadyTarget.result.status, `${label} target already latest`).not.toBe(0);

        // HTTP 404 while any of the 4 GA evidences exists -> fail closed
        const absentWithV2 = runGuardStep(step, {
          MAINTENANCE: 'true',
          MOCK_LATEST_STATUS: '404',
          MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
          MOCK_RELEASES_PAGES: JSON.stringify({
            1: {
              status: '200',
              body: [{ id: 100, tag_name: 'v2.0.0', draft: false, prerelease: false }],
            },
          }),
        });
        expect(absentWithV2.result.status, `${label} 404 with v2 stable`).not.toBe(0);

        for (const [evLabel, channelFiles] of [
          ['stable-version.txt', { 'stable-version.txt': { content: 'v2.0.0\n' } }],
          ['release-catalog.json', { 'release-catalog.json': { content: JSON.stringify({ 'v2.0.0': {} }) } }],
          ['withdrawn.json', { 'withdrawn.json': { content: JSON.stringify(['v2.0.0']) } }],
        ]) {
          const absentWithChannelV2 = runGuardStep(step, {
            MAINTENANCE: 'true',
            MOCK_LATEST_STATUS: '404',
            MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
            MOCK_UPDATE_CHANNEL_REF_STATUS: '200',
            MOCK_UPDATE_CHANNEL_FILES: JSON.stringify(channelFiles),
            MOCK_RELEASES_PAGES: JSON.stringify({
              1: { status: '200', body: [] },
            }),
          });
          expect(absentWithChannelV2.result.status, `${label} 404 with ${evLabel}`).not.toBe(0);
        }

        // HTTP 404 when no published v2 stable exists -> pre_latest_state=absent
        const genuineAbsent = runGuardStep(step, {
          MAINTENANCE: 'true',
          MOCK_LATEST_STATUS: '404',
          MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
          MOCK_RELEASES_PAGES: JSON.stringify({
            1: {
              status: '200',
              body: [{ id: 2, tag_name: 'v2.0.0-beta.5', draft: false, prerelease: true }],
            },
          }),
        });
        expect(genuineAbsent.result.status, `${label}: ${genuineAbsent.result.stderr}`).toBe(0);
        expect(genuineAbsent.outputs).toEqual({
          pre_latest_state: 'absent',
          pre_latest_tag: '',
          pre_latest_id: '',
        });

        // Non-200/404 Latest HTTP status -> fail closed
        const latest500 = runGuardStep(step, {
          MAINTENANCE: 'true',
          MOCK_LATEST_STATUS: '500',
          MOCK_LATEST_BODY: JSON.stringify({ message: 'Internal Server Error' }),
        });
        expect(latest500.result.status, `${label} HTTP 500`).not.toBe(0);
      }

      // T08: release.yml preflight with MAINTENANCE=false skips API calls cleanly
      const preGaReleasePreflight = runGuardStep(releaseFreezeStep, {
        MAINTENANCE: 'false',
        RELEASE_TAG: 'v1.14.12',
      });
      expect(preGaReleasePreflight.result.status, preGaReleasePreflight.result.stderr).toBe(0);
      expect(preGaReleasePreflight.calls).toEqual([]);
      expect(preGaReleasePreflight.outputs).toEqual({
        pre_latest_state: '',
        pre_latest_tag: '',
        pre_latest_id: '',
      });
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 20_000);

  it('enforces final Latest preservation on the complete Release reuse path in release.yml (T05)', () => {
    const releaseWorkflow = parse(readWorkflow('release.yml'));
    const publishJob = releaseWorkflow.jobs.publish_github_release;
    const checkoutStep = publishJob.steps.find((step) => step.name === 'Checkout release source');
    const reuseVerifyIdx = publishJob.steps.findIndex(
      (step) => step.name === 'Verify reused published maintenance GitHub Release'
    );
    const reuseSummaryIdx = publishJob.steps.findIndex(
      (step) => step.name === 'Reuse matching GitHub Release'
    );

    expect(checkoutStep?.if).toBe(
      "needs.inspect_github_release.outputs.publish == 'true' || needs.preflight.outputs.maintenance == 'true'"
    );
    expect(reuseVerifyIdx).toBeGreaterThan(0);
    expect(reuseVerifyIdx).toBeLessThan(reuseSummaryIdx);
    const reuseVerifyStep = publishJob.steps[reuseVerifyIdx];
    expect(reuseVerifyStep.if).toBe(
      "needs.inspect_github_release.outputs.publish != 'true' && needs.preflight.outputs.maintenance == 'true'"
    );
    // publish_update_index depends on publish_github_release so failure here blocks index mutation.
    expect(releaseWorkflow.jobs.publish_update_index.needs).toContain('publish_github_release');

    const workDir = mkdtempSync(path.join(tmpdir(), 'cpamp-reuse-latest-step-'));
    try {
      const binReleaseDir = path.join(workDir, 'bin', 'release');
      const notesDir = path.join(workDir, 'docs', 'release-notes');
      const mockBinDir = path.join(workDir, 'mock-bin');
      const runnerTemp = path.join(workDir, 'runner-temp');
      mkdirSync(binReleaseDir, { recursive: true });
      mkdirSync(notesDir, { recursive: true });
      mkdirSync(mockBinDir, { recursive: true });
      mkdirSync(runnerTemp, { recursive: true });
      for (const file of readdirSync(path.join(repoRoot, 'bin', 'release'))) {
        if (file.endsWith('.mjs')) {
          writeFileSync(
            path.join(binReleaseDir, file),
            readFileSync(path.join(repoRoot, 'bin', 'release', file), 'utf8')
          );
        }
      }

      const maintTag = 'v1.14.13';
      writeFileSync(path.join(notesDir, `${maintTag}-zh.md`), '# Maintenance Release\n');
      const validAssets = expectedReleaseAssetNames(maintTag).map((name) => ({
        name,
        size: 128,
        digest: `sha256:${'a'.repeat(64)}`,
        state: 'uploaded',
      }));
      const reusedRelease = {
        id: 11413,
        tag_name: maintTag,
        draft: false,
        prerelease: false,
        immutable: true,
        published_at: '2026-08-12T00:00:00Z',
        body: '# Maintenance Release\n',
        assets: validAssets,
      };

      const mockCurlPath = path.join(mockBinDir, 'curl');
      writeFileSync(
        mockCurlPath,
        `#!/usr/bin/env node
import { appendFileSync, writeFileSync } from 'node:fs';
const args = process.argv.slice(2);
let outputPath = '';
for (let i = 0; i < args.length; i += 1) {
  if (args[i] === '--output') outputPath = args[i + 1];
}
const url = args[args.length - 1] || '';
if (process.env.MOCK_CURL_LOG) appendFileSync(process.env.MOCK_CURL_LOG, url + '\\n');
if (url.endsWith('/releases/latest')) {
  writeFileSync(outputPath, process.env.MOCK_LATEST_BODY || '');
  process.stdout.write(process.env.MOCK_LATEST_STATUS || '200');
} else if (url.includes('/releases/tags/')) {
  writeFileSync(outputPath, process.env.MOCK_TAG_RELEASE_BODY || '');
  process.stdout.write(process.env.MOCK_TAG_RELEASE_STATUS || '200');
} else {
  process.stdout.write('500');
}
`
      );
      chmodSync(mockCurlPath, 0o755);

      const runReuseStep = (extraEnv) => {
        const curlLog = path.join(workDir, 'curl.log');
        writeFileSync(curlLog, '');
        const result = spawnSync('bash', ['-c', reuseVerifyStep.run], {
          cwd: workDir,
          env: {
            ...process.env,
            PATH: `${mockBinDir}:${process.env.PATH}`,
            RUNNER_TEMP: runnerTemp,
            GITHUB_TOKEN: 'test-token',
            GITHUB_API_URL: 'https://api.github.example',
            GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
            RELEASE_TAG: maintTag,
            RELEASE_ID: '11413',
            EXPECTED_PRERELEASE: 'false',
            EXPECTED_MAINTENANCE: 'true',
            PRE_LATEST_STATE: 'present',
            PRE_LATEST_TAG: 'v2.0.0',
            PRE_LATEST_ID: '100',
            MOCK_CURL_LOG: curlLog,
            MOCK_TAG_RELEASE_STATUS: '200',
            MOCK_TAG_RELEASE_BODY: JSON.stringify(reusedRelease),
            ...extraEnv,
          },
          encoding: 'utf8',
        });
        return { result, urls: readFileSync(curlLog, 'utf8').trim().split('\n').filter(Boolean) };
      };

      // Latest preserved during Docker window -> pass
      const intact = runReuseStep({
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 100, tag_name: 'v2.0.0' }),
      });
      expect(intact.result.status, intact.result.stderr).toBe(0);
      expect(intact.urls).toEqual([
        `https://api.github.example/repos/cpamp-hq/cpamp/releases/tags/${maintTag}`,
        'https://api.github.example/repos/cpamp-hq/cpamp/releases/latest',
      ]);

      // T05: Latest drifted during Docker window -> fail closed (blocks publish_update_index)
      const drifted = runReuseStep({
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 90, tag_name: 'v1.14.12' }),
      });
      expect(drifted.result.status).not.toBe(0);
      expect(drifted.result.stderr).toContain('GitHub Latest Release drifted');

      // T05: Latest disappeared (404) during Docker window -> fail closed
      const vanished = runReuseStep({
        MOCK_LATEST_STATUS: '404',
        MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(vanished.result.status).not.toBe(0);
      expect(vanished.result.stderr).toContain('GitHub Latest Release disappeared');

      // T05: Maintenance release became Latest during Docker window -> fail closed
      const promoted = runReuseStep({
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 11413, tag_name: maintTag }),
      });
      expect(promoted.result.status).not.toBe(0);
      expect(promoted.result.stderr).toContain('must not become GitHub Latest');

      // T05: Reused Release ID changed or disappeared -> fail closed
      const swappedRelease = runReuseStep({
        MOCK_TAG_RELEASE_BODY: JSON.stringify({ ...reusedRelease, id: 99999 }),
        MOCK_LATEST_STATUS: '200',
        MOCK_LATEST_BODY: JSON.stringify({ id: 100, tag_name: 'v2.0.0' }),
      });
      expect(swappedRelease.result.status).not.toBe(0);
      expect(swappedRelease.result.stderr).toContain('id mismatch');

      const missingRelease = runReuseStep({
        MOCK_TAG_RELEASE_STATUS: '404',
        MOCK_TAG_RELEASE_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(missingRelease.result.status).not.toBe(0);

      // P2-01: Complete reuse with pre_latest_state=absent: 404 passes, 200 (even other release!) fails closed
      const reuseAbsentPass = runReuseStep({
        PRE_LATEST_STATE: 'absent',
        PRE_LATEST_TAG: '',
        PRE_LATEST_ID: '',
        MOCK_LATEST_STATUS: '404',
        MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(reuseAbsentPass.result.status, reuseAbsentPass.result.stderr).toBe(0);

      for (const otherRelease of [
        { id: 200, tag_name: 'v2.0.0' },
        { id: 90, tag_name: 'v1.14.12' },
        { id: 11413, tag_name: maintTag },
      ]) {
        const reuseAbsentToPresent = runReuseStep({
          PRE_LATEST_STATE: 'absent',
          PRE_LATEST_TAG: '',
          PRE_LATEST_ID: '',
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify(otherRelease),
        });
        expect(reuseAbsentToPresent.result.status).not.toBe(0);
        expect(reuseAbsentToPresent.result.stderr).toContain(
          'GitHub Latest release transitioned from absent to present'
        );
      }
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 20_000);

  it('enforces absent -> present fail-closed check in release-publish-recovery.yml final verification (P2-01)', () => {
    const recoveryWorkflow = parse(readWorkflow('release-publish-recovery.yml'));
    const finalVerifyStep = recoveryWorkflow.jobs.publish_github_release.steps.find(
      (step) => step.name === 'Verify final GitHub Release and exact asset digests'
    );
    expect(finalVerifyStep?.run).toBeDefined();

    const workDir = mkdtempSync(path.join(tmpdir(), 'cpamp-recovery-final-step-'));
    try {
      const binReleaseDir = path.join(workDir, 'bin', 'release');
      const mockBinDir = path.join(workDir, 'mock-bin');
      const runnerTemp = path.join(workDir, 'runner-temp');
      mkdirSync(binReleaseDir, { recursive: true });
      mkdirSync(mockBinDir, { recursive: true });
      mkdirSync(runnerTemp, { recursive: true });
      for (const file of readdirSync(path.join(repoRoot, 'bin', 'release'))) {
        if (file.endsWith('.mjs')) {
          writeFileSync(
            path.join(binReleaseDir, file),
            readFileSync(path.join(repoRoot, 'bin', 'release', file), 'utf8')
          );
        }
      }

      const maintTag = 'v1.14.13';
      const releaseSha = 'e'.repeat(40);
      const notesBody = '# Maintenance Recovery\n';
      const mockGitPath = path.join(mockBinDir, 'git');
      writeFileSync(
        mockGitPath,
        `#!/usr/bin/env node
if (process.argv[2] === 'show') {
  process.stdout.write(${JSON.stringify(notesBody)});
}
`
      );
      chmodSync(mockGitPath, 0o755);

      const mockCurlPath = path.join(mockBinDir, 'curl');
      writeFileSync(
        mockCurlPath,
        `#!/usr/bin/env node
import { writeFileSync } from 'node:fs';
const args = process.argv.slice(2);
let outputPath = '';
for (let i = 0; i < args.length; i += 1) {
  if (args[i] === '--output') outputPath = args[i + 1];
}
const url = args[args.length - 1] || '';
if (url.endsWith('/releases/latest')) {
  writeFileSync(outputPath, process.env.MOCK_LATEST_BODY || '');
  process.stdout.write(process.env.MOCK_LATEST_STATUS || '200');
} else {
  writeFileSync(outputPath, process.env.MOCK_RELEASE_BODY || '');
  process.stdout.write('200');
}
`
      );
      chmodSync(mockCurlPath, 0o755);

      const validAssets = expectedReleaseAssetNames(maintTag).map((name) => ({
        name,
        size: 128,
        digest: `sha256:${'a'.repeat(64)}`,
        state: 'uploaded',
      }));
      const recoveryRelease = {
        id: 11413,
        tag_name: maintTag,
        draft: false,
        prerelease: false,
        immutable: true,
        published_at: '2026-08-12T00:00:00Z',
        body: notesBody,
        assets: validAssets,
      };

      const runFinalStep = (extraEnv) =>
        spawnSync('bash', ['-c', finalVerifyStep.run], {
          cwd: workDir,
          env: {
            ...process.env,
            PATH: `${mockBinDir}:${process.env.PATH}`,
            RUNNER_TEMP: runnerTemp,
            GITHUB_STEP_SUMMARY: path.join(workDir, 'summary.md'),
            GITHUB_TOKEN: 'test-token',
            GITHUB_API_URL: 'https://api.github.example',
            GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
            RELEASE_TAG: maintTag,
            RELEASE_SHA: releaseSha,
            RELEASE_ID: '11413',
            EXPECTED_PRERELEASE: 'false',
            EXPECTED_MAINTENANCE: 'true',
            EXPECTED_ASSET_MANIFEST: JSON.stringify(
              validAssets.map(({ name, size, digest }) => ({ name, size, digest }))
            ),
            MOCK_RELEASE_BODY: JSON.stringify(recoveryRelease),
            ...extraEnv,
          },
          encoding: 'utf8',
        });

      const absentClean = runFinalStep({
        PRE_LATEST_STATE: 'absent',
        PRE_LATEST_TAG: '',
        PRE_LATEST_ID: '',
        MOCK_LATEST_STATUS: '404',
        MOCK_LATEST_BODY: JSON.stringify({ message: 'Not Found' }),
      });
      expect(absentClean.status, absentClean.stderr).toBe(0);

      for (const otherRelease of [
        { id: 200, tag_name: 'v2.0.0' },
        { id: 90, tag_name: 'v1.14.12' },
        { id: 11413, tag_name: maintTag },
      ]) {
        const absentToPresent = runFinalStep({
          PRE_LATEST_STATE: 'absent',
          PRE_LATEST_TAG: '',
          PRE_LATEST_ID: '',
          MOCK_LATEST_STATUS: '200',
          MOCK_LATEST_BODY: JSON.stringify(otherRelease),
        });
        expect(absentToPresent.status).not.toBe(0);
        expect(absentToPresent.stderr).toContain(
          'GitHub Latest release transitioned from absent to present'
        );
      }
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 20_000);

  it('re-verifies remote tag and maintenance/main ancestry across recovery jobs (T06, T07, T08)', () => {
    const recoveryWorkflow = parse(readWorkflow('release-publish-recovery.yml'));
    const dockerSteps = recoveryWorkflow.jobs.build_and_push_docker.steps;
    const publishSteps = recoveryWorkflow.jobs.publish_github_release.steps;

    const dockerInitialStep = dockerSteps.find(
      (step) => step.name === 'Verify the immutable source remains current'
    );
    const dockerPrePushIdx = dockerSteps.findIndex(
      (step) => step.name === 'Reverify remote tag and source ancestry before Docker push'
    );
    const dockerLoginIdx = dockerSteps.findIndex(
      (step) => step.name === 'Login to GitHub Container Registry'
    );
    const dockerPushIdx = dockerSteps.findIndex(
      (step) => step.name === 'Build and publish Manager Server images'
    );
    const publishVerifyIdx = publishSteps.findIndex(
      (step) => step.name === 'Verify the immutable source remains unchanged'
    );
    const publishDraftIdx = publishSteps.findIndex(
      (step) => step.name === 'Publish the verified draft GitHub Release'
    );

    expect(dockerInitialStep?.run).toBeDefined();
    expect(dockerPrePushIdx).toBeGreaterThan(0);
    expect(dockerPrePushIdx).toBeLessThan(dockerLoginIdx);
    expect(dockerLoginIdx).toBeLessThan(dockerPushIdx);
    expect(publishVerifyIdx).toBeGreaterThan(0);
    expect(publishVerifyIdx).toBeLessThan(publishDraftIdx);

    const dockerPrePushStep = dockerSteps[dockerPrePushIdx];
    const publishVerifyStep = publishSteps[publishVerifyIdx];
    const verifiedSteps = [
      { label: 'build_and_push_docker initial', step: dockerInitialStep, maintVar: 'MAINTENANCE' },
      { label: 'build_and_push_docker pre-push', step: dockerPrePushStep, maintVar: 'MAINTENANCE' },
      {
        label: 'publish_github_release pre-publish',
        step: publishVerifyStep,
        maintVar: 'EXPECTED_MAINTENANCE',
      },
    ];

    for (const { label, step } of verifiedSteps) {
      expect(step.run, `${label} remote ls-remote tag`).toContain(
        'git ls-remote --tags origin "refs/tags/${RELEASE_TAG}" "refs/tags/${RELEASE_TAG}^{}"'
      );
      expect(step.run, `${label} fetch origin/main`).toContain(
        'git fetch --no-tags origin +refs/heads/main:refs/remotes/origin/main'
      );
      expect(step.run, `${label} maint ancestry`).toContain(
        'git merge-base --is-ancestor "${RELEASE_SHA}" origin/maint/1.14'
      );
      expect(step.run, `${label} main ancestry`).toContain(
        'git merge-base --is-ancestor "${RELEASE_SHA}" origin/main'
      );
    }

    const baseDir = mkdtempSync(path.join(tmpdir(), 'cpamp-recovery-git-verify-'));
    const originRepo = path.join(baseDir, 'origin.git');
    const seedRepo = path.join(baseDir, 'seed');
    const cloneRepo = path.join(baseDir, 'clone');
    const gitIn = (cwd, args) =>
      execFileSync('git', args, {
        cwd,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      }).trim();

    try {
      gitIn(baseDir, ['init', '--quiet', '--bare', originRepo]);
      gitIn(baseDir, ['init', '--quiet', '--initial-branch=main', seedRepo]);
      gitIn(seedRepo, ['config', 'user.name', 'CI Test']);
      gitIn(seedRepo, ['config', 'user.email', 'ci-test@example.invalid']);
      gitIn(seedRepo, ['config', 'commit.gpgsign', 'false']);
      gitIn(seedRepo, ['config', 'tag.gpgsign', 'false']);
      gitIn(seedRepo, ['remote', 'add', 'origin', originRepo]);

      // Fork point on main
      writeFileSync(path.join(seedRepo, 'version.txt'), 'v1.14.12\n');
      gitIn(seedRepo, ['add', 'version.txt']);
      gitIn(seedRepo, ['commit', '--quiet', '-m', 'fork-point']);
      const forkSha = gitIn(seedRepo, ['rev-parse', 'HEAD']);
      gitIn(seedRepo, ['tag', '-a', 'v1.14.12', '-m', 'v1.14.12', forkSha]);
      gitIn(seedRepo, ['push', '--quiet', 'origin', 'main', 'refs/tags/v1.14.12']);

      // Advance main (v2 line)
      writeFileSync(path.join(seedRepo, 'version.txt'), 'v2.0.0\n');
      gitIn(seedRepo, ['add', 'version.txt']);
      gitIn(seedRepo, ['commit', '--quiet', '-m', 'main-v2']);
      const mainV2Sha = gitIn(seedRepo, ['rev-parse', 'HEAD']);
      gitIn(seedRepo, ['push', '--quiet', 'origin', 'main']);

      // Create maint/1.14 from fork point with strictly post-fork commit
      gitIn(seedRepo, ['checkout', '--quiet', '-b', 'maint/1.14', forkSha]);
      writeFileSync(path.join(seedRepo, 'maint.txt'), 'v1.14.13\n');
      gitIn(seedRepo, ['add', 'maint.txt']);
      gitIn(seedRepo, ['commit', '--quiet', '-m', 'maint-13']);
      const maint13Sha = gitIn(seedRepo, ['rev-parse', 'HEAD']);
      gitIn(seedRepo, ['tag', '-a', 'v1.14.13', '-m', 'v1.14.13', maint13Sha]);
      gitIn(seedRepo, ['push', '--quiet', 'origin', 'maint/1.14', 'refs/tags/v1.14.13']);

      // Clone as runner checkout (caches local refs/tags/v1.14.13 and stale origin/main)
      gitIn(baseDir, ['clone', '--quiet', originRepo, cloneRepo]);
      gitIn(cloneRepo, ['fetch', '--quiet', '--tags', 'origin']);
      gitIn(cloneRepo, ['fetch', '--quiet', '--no-tags', 'origin', '+refs/heads/maint/1.14:refs/remotes/origin/maint/1.14']);

      const runGitStep = ({ step, maintVar }, extraEnv) =>
        spawnSync('bash', ['-c', step.run], {
          cwd: cloneRepo,
          env: {
            ...process.env,
            RELEASE_TAG: 'v1.14.13',
            RELEASE_SHA: maint13Sha,
            DISPATCH_SHA: maint13Sha,
            GITHUB_SHA: maint13Sha,
            [maintVar]: 'true',
            ...extraEnv,
          },
          encoding: 'utf8',
        });

      // 1. Valid annotated remote tag + strictly post-fork maint/1.14 ancestry -> PASSES on all 3 steps
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} annotated tag: ${res.stderr}`).toBe(0);
      }

      // 2. Valid lightweight remote tag pointing to RELEASE_SHA -> PASSES on all 3 steps
      gitIn(originRepo, ['update-ref', 'refs/tags/v1.14.13', maint13Sha]);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} lightweight tag: ${res.stderr}`).toBe(0);
      }

      // 3. T06: Remote tag deleted on origin (while local clone STILL has refs/tags/v1.14.13) -> FAIL CLOSED
      gitIn(originRepo, ['update-ref', '-d', 'refs/tags/v1.14.13']);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} deleted remote tag`).not.toBe(0);
        expect(res.stderr).toContain('Remote tag refs/tags/v1.14.13 is missing on origin');
      }

      // 4. T06: Remote tag repointed on origin to a different commit (lightweight & annotated) -> FAIL CLOSED
      gitIn(originRepo, ['update-ref', 'refs/tags/v1.14.13', forkSha]);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} drifted lightweight tag`).not.toBe(0);
        expect(res.stderr).toContain('Remote tag refs/tags/v1.14.13 no longer points');
      }
      gitIn(seedRepo, ['tag', '-f', '-a', 'v1.14.13', '-m', 'moved', mainV2Sha]);
      gitIn(seedRepo, ['push', '--quiet', '--force', 'origin', 'refs/tags/v1.14.13']);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} drifted annotated tag`).not.toBe(0);
        expect(res.stderr).toContain('Remote tag refs/tags/v1.14.13 no longer points');
      }

      // Restore valid annotated remote tag for T07
      gitIn(seedRepo, ['tag', '-f', '-a', 'v1.14.13', '-m', 'v1.14.13', maint13Sha]);
      gitIn(seedRepo, ['push', '--quiet', '--force', 'origin', 'refs/tags/v1.14.13']);

      // 5. T07: origin/main advances to include RELEASE_SHA (without updating cloneRepo beforehand) -> FAIL CLOSED
      gitIn(seedRepo, ['checkout', '--quiet', 'main']);
      gitIn(seedRepo, ['merge', '--quiet', '--no-edit', 'maint/1.14']);
      gitIn(seedRepo, ['push', '--quiet', 'origin', 'main']);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {});
        expect(res.status, `${entry.label} origin/main ancestry drift`).not.toBe(0);
        expect(res.stderr).toContain('is reachable from origin/main');
      }

      // 6. T07: origin/maint/1.14 rewritten so RELEASE_SHA is no longer an ancestor -> FAIL CLOSED
      gitIn(originRepo, ['update-ref', 'refs/heads/main', mainV2Sha]);
      gitIn(originRepo, ['update-ref', 'refs/heads/maint/1.14', forkSha]);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {
          DISPATCH_SHA: forkSha,
          GITHUB_SHA: forkSha,
        });
        expect(res.status, `${entry.label} maint/1.14 ancestry broken`).not.toBe(0);
        expect(res.stderr).toContain('is no longer contained in current origin/maint/1.14');
      }

      // 7. T08: Pre-GA mainline recovery (maintenance=false) on origin/main passes cleanly
      gitIn(originRepo, ['update-ref', 'refs/heads/main', forkSha]);
      for (const entry of verifiedSteps) {
        const res = runGitStep(entry, {
          RELEASE_TAG: 'v1.14.12',
          RELEASE_SHA: forkSha,
          DISPATCH_SHA: forkSha,
          GITHUB_SHA: forkSha,
          [entry.maintVar]: 'false',
        });
        expect(res.status, `${entry.label} pre-GA mainline: ${res.stderr}`).toBe(0);
      }
    } finally {
      rmSync(baseDir, { recursive: true, force: true });
    }
  }, 20_000);
});
