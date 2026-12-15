import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vitest';
import {
  authorizeReleaseDispatch,
  runCli,
  validateDryRunRecord,
} from '../bin/release/authorize-release-dispatch.mjs';
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const workflow = readFileSync(path.join(repoRoot, '.github', 'workflows', 'release.yml'), 'utf8');
const recovery = readFileSync(path.join(repoRoot, '.github', 'workflows', 'release-publish-recovery.yml'), 'utf8');
const updateIndex = readFileSync(path.join(repoRoot, '.github', 'workflows', 'update-index-publish.yml'), 'utf8');
const authorization = readFileSync(
  path.join(repoRoot, 'bin', 'release', 'authorize-release-dispatch.mjs'),
  'utf8'
);

const indexOfRequired = (text, value) => {
  const index = text.indexOf(value);
  expect(index, `missing expected release workflow contract: ${value}`).toBeGreaterThanOrEqual(0);
  return index;
};

describe('web release publish workflow', () => {
  it('exposes explicit dry-run and publish dispatch inputs', () => {
    expect(workflow).toContain('workflow_dispatch:');
    expect(workflow).toContain('mode:');
    expect(workflow).toContain('- dry-run');
    expect(workflow).toContain('- publish');
    expect(workflow).toContain('expected_sha:');
    expect(workflow).toContain('dry_run_id:');
    expect(workflow).toContain('confirm_publish:');
    expect(workflow).toContain("Release dispatch must run from main");
  });

  it('binds publish authorization to the exact main SHA and successful prior dry-run', () => {
    expect(authorization).toContain('Publish dispatch requires expected_sha to match the exact main SHA');
    expect(authorization).toContain('Publish dispatch requires a successful dry_run_id');
    expect(authorization).toContain('The supplied run is not the expected successful dry-run');
    expect(authorization).toContain('run?.head_branch !== expectedBranch');
    expect(authorization).toContain("run?.path !== releaseWorkflowPath");
    expect(authorization).toContain('confirmPublish !== true');
  });

  it('creates the tag inside the publish run instead of depending on recursive tag events', () => {
    expect(authorization).toContain("mode === 'publish' ? 'create-tag' : 'validate'");
    expect(authorization).toContain("ref: `refs/tags/${releaseTag}`");
    expect(authorization).toContain("method: 'POST'");
    expect(authorization).toContain('validateTagRef({ ref: verifiedTag, releaseTag, releaseSha })');
  });

  it('allows reruns to reuse only the exact tag created by the original publish attempt', () => {
    expect(authorization).toContain('Release workflow attempt must be a positive integer');
    expect(authorization).toContain('Release tag already exists before first publish attempt');
    expect(authorization).toContain('currentAttempt === 1');
    expect(authorization).toContain('tagReused: true');
    expect(authorization).toContain('does not point directly to');
  });

  it('pins OCI provenance to the release SHA and version', () => {
    expect(workflow).toContain('org.opencontainers.image.revision=${{ env.RELEASE_SHA }}');
    expect(workflow).toContain('org.opencontainers.image.version=${{ env.RELEASE_VERSION }}');
    expect(workflow).toContain('org.opencontainers.image.source=${{ github.server_url }}/${{ github.repository }}');
  });

  it('verifies pushed image provenance before publishing the draft GitHub Release', () => {
    const verifyIndex = indexOfRequired(workflow, "import { verifyImage } from './bin/release/publish-update-index.mjs';");
    const publishIndex = indexOfRequired(workflow, 'Publish verified draft GitHub Release');
    expect(verifyIndex).toBeLessThan(publishIndex);
    expect(workflow).toContain('Registry digest mismatch');
  });

  it('uses the package owner credential only for the legacy registry in all publication paths', () => {
    for (const source of [workflow, recovery, updateIndex]) {
      expect(source).toContain('username: seakee');
      expect(source).toContain('password: ${{ secrets.LEGACY_GHCR_TOKEN }}');
      expect(source).toContain('GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}');
      expect(source).not.toContain('password: ${{ secrets.GITHUB_TOKEN }}');
    }
    expect(recovery).toContain('--user "seakee:${LEGACY_GHCR_TOKEN}"');
    expect(recovery).not.toContain('--user "${GITHUB_ACTOR}:${GITHUB_TOKEN}"');
  });

  it('restricts recovery to a failed tagged push or the exact authorized publish dispatch', () => {
    expect(recovery).toContain('[ "${run_event}" = "workflow_dispatch" ]');
    expect(recovery).toContain('expected_branch=main');
    expect(recovery).toContain('expected_branch=maint/1.14');
    expect(recovery).toContain('[ "${run_head_branch}" = "${expected_branch}" ]');
    expect(recovery).toContain('[ "${run_title}" = "Build and Release · publish · ${RELEASE_TAG}" ]');
    expect(recovery).toContain('[ "${run_head_sha}" != "${release_sha}" ]');
    expect(recovery).toContain('[ "${authorize_job_result}" != "success" ]');
    expect(recovery).toContain('[ "${inspect_job_result}" = "success" ] && [ "${docker_job_result}" = "failure" ]');
    expect(recovery).toContain('Docker registries contain a partial release tag set; automatic recovery is unsafe.');
    expect(recovery).toContain("needs.publish_update_index.result == 'success'");
    expect(recovery).toContain("maintenance: ${{ needs.prepare_release.outputs.maintenance == 'true' }}");
  });

  it.skipIf(spawnSync('jq', ['--version']).error?.code === 'ENOENT' && !process.env.CI)(
    'executes the actual final recovery jq asset check and rejects inconsistent release metadata',
    () => {
      const filter = recovery.match(/jq -e --argjson expected "\$\{EXPECTED_ASSET_MANIFEST\}" '([\s\S]*?)' "\$\{release_json\}" >\/dev\/null/)?.[1];
      expect(filter).toBeDefined();
      const expected = [
        { name: 'a', size: 12, digest: 'sha256:' + 'a'.repeat(64) },
        { name: 'b', size: 34, digest: 'sha256:' + 'b'.repeat(64) },
      ];
      const assets = expected.map((asset) => ({ ...asset, state: 'uploaded' }));
      const run = (release) =>
        spawnSync('jq', ['-e', '--argjson', 'expected', JSON.stringify(expected), filter], {
          input: JSON.stringify(release),
          encoding: 'utf8',
        });

      const valid = run({ draft: false, assets });
      expect(valid.error).toBeUndefined();
      expect(valid.stderr).toBe('');
      expect(valid.status).toBe(0);
      expect(valid.stdout.trim()).toBe('true');

      for (const invalid of [
        { draft: true, assets },
        { draft: false, assets: assets.slice(0, 1) },
        { draft: false, assets: [{ ...assets[0], size: 13 }, assets[1]] },
        { draft: false, assets: [{ ...assets[0], digest: 'sha256:wrong' }, assets[1]] },
        { draft: false, assets: [{ ...assets[0], state: 'new' }, assets[1]] },
        { draft: false, assets: [{ ...assets[0], name: 'foreign' }, assets[1]] },
      ]) {
        const result = run(invalid);
        expect(result.stderr).toBe('');
        expect(result.status).toBe(1);
        expect(result.stdout.trim()).toBe('false');
      }
    }
  );

  it('keeps Telegram non-idempotent delivery out of release reruns', () => {
    expect(workflow).toContain('github.run_attempt == 1');
    expect(workflow).toContain('bash bin/release/send-telegram-release.sh');
  });
});

describe('release dispatch authorization branch binding', () => {
  const repository = 'cpamp-hq/cpamp';
  const releaseSha = 'a'.repeat(40);
  const makeDryRun = ({
    releaseTag = 'v1.14.13',
    headBranch = 'maint/1.14',
    headSha = releaseSha,
    workflowPath = '.github/workflows/release.yml',
    workflowName = 'Build and Release',
  } = {}) => ({
    id: 4242,
    path: workflowPath,
    name: workflowName,
    display_title: `Build and Release · dry-run · ${releaseTag}`,
    event: 'workflow_dispatch',
    status: 'completed',
    conclusion: 'success',
    head_sha: headSha,
    head_branch: headBranch,
    run_attempt: 1,
    repository: { full_name: repository },
    head_repository: { full_name: repository },
  });

  const makeFetch = (dryRun) => async (url) => {
    if (url.includes('/git/ref/tags/')) return new Response('{}', { status: 404 });
    if (url.endsWith(`/actions/runs/${dryRun.id}`)) {
      return new Response(JSON.stringify(dryRun), { status: 200 });
    }
    throw new Error(`Unexpected request: ${url}`);
  };

  it('accepts a maint/1.14 dry-run for a maint/1.14 publish dispatch', async () => {
    const dryRun = makeDryRun({ releaseTag: 'v1.14.13', headBranch: 'maint/1.14' });
    const result = await authorizeReleaseDispatch({
      action: 'validate',
      mode: 'publish',
      releaseTag: 'v1.14.13',
      releaseSha,
      expectedSha: releaseSha,
      expectedBranch: 'maint/1.14',
      dryRunId: String(dryRun.id),
      confirmPublish: true,
      repository,
      token: 'fixture-token',
      fetchImpl: makeFetch(dryRun),
    });
    expect(result).toMatchObject({
      action: 'validate',
      mode: 'publish',
      dryRunId: dryRun.id,
      dryRunAttempt: 1,
    });
  });

  it('rejects reusing a main dry-run for a maint/1.14 publish dispatch', async () => {
    const dryRun = makeDryRun({ releaseTag: 'v1.14.13', headBranch: 'main' });
    await expect(
      authorizeReleaseDispatch({
        action: 'validate',
        mode: 'publish',
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedSha: releaseSha,
        expectedBranch: 'maint/1.14',
        dryRunId: String(dryRun.id),
        confirmPublish: true,
        repository,
        token: 'fixture-token',
        fetchImpl: makeFetch(dryRun),
      })
    ).rejects.toThrow('not the expected successful dry-run');
  });

  it('rejects reusing a maint/1.14 dry-run for a main publish dispatch', async () => {
    const dryRun = makeDryRun({ releaseTag: 'v1.14.13', headBranch: 'maint/1.14' });
    await expect(
      authorizeReleaseDispatch({
        action: 'validate',
        mode: 'publish',
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedSha: releaseSha,
        expectedBranch: 'main',
        dryRunId: String(dryRun.id),
        confirmPublish: true,
        repository,
        token: 'fixture-token',
        fetchImpl: makeFetch(dryRun),
      })
    ).rejects.toThrow('not the expected successful dry-run');
  });

  it('rejects mismatched SHA, version, ref, or workflow identity', () => {
    expect(() =>
      validateDryRunRecord({
        run: makeDryRun({ headSha: 'b'.repeat(40) }),
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedBranch: 'maint/1.14',
        repository,
      })
    ).toThrow('not the expected successful dry-run');

    expect(() =>
      validateDryRunRecord({
        run: makeDryRun({ releaseTag: 'v1.14.12' }),
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedBranch: 'maint/1.14',
        repository,
      })
    ).toThrow('not the expected successful dry-run');

    expect(() =>
      validateDryRunRecord({
        run: makeDryRun({ headBranch: 'dev' }),
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedBranch: 'dev',
        repository,
      })
    ).toThrow('Unsupported expected branch');

    expect(() =>
      validateDryRunRecord({
        run: makeDryRun({ workflowPath: '.github/workflows/other.yml' }),
        releaseTag: 'v1.14.13',
        releaseSha,
        expectedBranch: 'maint/1.14',
        repository,
      })
    ).toThrow('not the expected successful dry-run');
  });

  it('emits structured JSON with ok, dryRunId, and tagCreated/tagReused from runCli', async () => {
    const dryRun = makeDryRun({ releaseTag: 'v1.14.13', headBranch: 'maint/1.14' });
    const envKeys = [
      'RELEASE_ACTION',
      'RELEASE_MODE',
      'RELEASE_TAG',
      'RELEASE_SHA',
      'EXPECTED_SHA',
      'EXPECTED_BRANCH',
      'DRY_RUN_ID',
      'CONFIRM_PUBLISH',
      'GITHUB_RUN_ATTEMPT',
      'GITHUB_REPOSITORY',
      'GITHUB_TOKEN',
    ];
    const savedEnv = Object.fromEntries(envKeys.map((key) => [key, process.env[key]]));
    const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
    try {
      Object.assign(process.env, {
        RELEASE_ACTION: 'validate',
        RELEASE_MODE: 'publish',
        RELEASE_TAG: 'v1.14.13',
        RELEASE_SHA: releaseSha,
        EXPECTED_SHA: releaseSha,
        EXPECTED_BRANCH: 'maint/1.14',
        DRY_RUN_ID: String(dryRun.id),
        CONFIRM_PUBLISH: 'true',
        GITHUB_RUN_ATTEMPT: '1',
        GITHUB_REPOSITORY: repository,
        GITHUB_TOKEN: 'fixture-token',
      });
      await runCli({ fetchImpl: makeFetch(dryRun) });
      expect(logSpy).toHaveBeenCalledTimes(1);
      const payload = JSON.parse(logSpy.mock.calls[0][0]);
      expect(payload).toMatchObject({
        ok: true,
        mode: 'publish',
        dryRunId: dryRun.id,
        tagCreated: false,
        tagReused: false,
      });
    } finally {
      logSpy.mockRestore();
      for (const key of envKeys) {
        if (savedEnv[key] === undefined) delete process.env[key];
        else process.env[key] = savedEnv[key];
      }
    }
  });
});