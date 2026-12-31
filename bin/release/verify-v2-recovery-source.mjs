import { createHash } from 'node:crypto';
import { createReadStream, existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { v2ReleaseLinePolicy } from './release-line-policy.mjs';
import {
  validateV2Pairing,
  v2EmbeddedComposeFilename,
  v2NativeArchiveNames,
  v2NativePlatforms,
  v2PairingFilename,
  v2SlotArchiveNames,
  v2SlotPlatforms,
} from './update-contract.mjs';

const fail = (message) => {
  throw new Error(message);
};

const POSITIVE_INT_RE = /^[1-9][0-9]*$/;
const SHA40_RE = /^[0-9a-f]{40}$/;
const SHA256_DIGEST_RE = /^sha256:[0-9a-f]{64}$/;
const REPO_RE = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
const EPHEMERAL_SLOT_KEY_FILENAME = 'ephemeral-slot-signing-key.pub.json';

export const MINIMUM_V2_RECOVERY_CONTRACT =
  'Minimum v2 Beta recovery contract: embedded-candidate-<tag>-attempt-<N> + 6-platform MWN native (linux/darwin/windows x amd64/arm64) + dual-arch production-signed slot (linux/amd64 + linux/arm64) + OCI layout archive (embedded-oci-slim-<tag>-attempt-<N> / embedded-oci-full-<tag>-attempt-<N>) for single-role partial recovery.';

export const RECOVERY_CHECKPOINT_SCHEMA_VERSION = 2;
export const RECOVERABLE_RUN_CONCLUSIONS = Object.freeze(['failure', 'timed_out', 'cancelled']);
export const RECOVERABLE_JOB_CONCLUSIONS = Object.freeze(['failure', 'timed_out', 'cancelled']);

// Exact workflow job display names returned by GitHub Actions /attempts/<n>/jobs.
// Reusable workflow jobs are reported as "<caller_name_or_id> / <callee_name_or_id>".
// Strict exact-set matching only; no substring or regex fallback.
const UPDATE_INDEX_REUSABLE_JOB_NAMES = Object.freeze([
  'publish_update_index / publish',
  'Publish v2 update-index-v2.json / Publish Update Channel Index',
  'Publish v2 update-index-v2.json / publish',
  'publish_update_index / Publish Update Channel Index',
]);

export const RELEASE_WORKFLOW_JOB_NAMES = Object.freeze({
  preflight: Object.freeze(['Release preflight']),
  buildAssets: Object.freeze(['Build release assets']),
  inspect: Object.freeze(['Inspect GitHub Release state']),
  docker: Object.freeze(['Build and publish Docker images']),
  packageV2: Object.freeze(['Package v2 release assets']),
  publish: Object.freeze(['Publish GitHub Release']),
  publishIndex: UPDATE_INDEX_REUSABLE_JOB_NAMES,
  reconcileAliases: Object.freeze(['Reconcile v2 Beta image aliases']),
  reconcileStableAliases: Object.freeze(['Reconcile v2 Stable image aliases']),
  promoteLatest: Object.freeze(['Promote v2 Stable GitHub Latest']),
  notify: Object.freeze(['Notify Telegram']),
});

export const RECOVERY_WORKFLOW_JOB_NAMES = Object.freeze({
  prepare: Object.freeze(['Validate and prepare GitHub Release']),
  recoverV2: Object.freeze(['Recover v2 Beta single-image, MWN native, and GitHub Prerelease']),
  publishIndex: UPDATE_INDEX_REUSABLE_JOB_NAMES,
  reconcileAliases: Object.freeze(['Reconcile v2 Beta image aliases']),
  reconcileStableAliases: Object.freeze(['Reconcile v2 Stable image aliases']),
  promoteLatest: Object.freeze(['Promote v2 Stable GitHub Latest']),
  notify: Object.freeze(['Optionally recover Telegram notification']),
});

export async function sha256FileStreaming(filePath) {
  if (!filePath || !existsSync(filePath) || !statSync(filePath).isFile()) {
    fail(`Missing file for SHA-256 verification: ${String(filePath)}`);
  }
  const hash = createHash('sha256');
  let size = 0;
  await new Promise((resolvePromise, rejectPromise) => {
    const stream = createReadStream(filePath, { highWaterMark: 1024 * 1024 });
    stream.on('data', (chunk) => {
      size += chunk.length;
      hash.update(chunk);
    });
    stream.on('error', rejectPromise);
    stream.on('end', resolvePromise);
  });
  return {
    size,
    sha256: `sha256:${hash.digest('hex')}`,
  };
}

const parseIsoTimestamp = (value, label) => {
  if (typeof value !== 'string' || !value.trim()) {
    fail(`Missing or empty timestamp for ${label}.`);
  }
  const ms = Date.parse(value);
  if (!Number.isFinite(ms)) {
    fail(`Invalid ISO-8601 timestamp for ${label}: ${String(value)}.`);
  }
  return ms;
};

const resolveRunAttemptWindow = (run, runLabel, runAttempt) => {
  if (run?.run_started_at !== undefined && run?.run_started_at !== null && run?.run_started_at !== '') {
    return {
      raw: String(run.run_started_at),
      ms: parseIsoTimestamp(run.run_started_at, `${runLabel}.run_started_at`),
    };
  }
  if (runAttempt > 1) {
    fail(
      `${runLabel} has run_attempt=${runAttempt} without run_started_at; refusing multi-attempt provenance without an attempt start timestamp.`
    );
  }
  return { raw: '', ms: null };
};

async function resolveAttemptJobProvenance({
  jobMap,
  run,
  runAttempt,
  runStartedWindow,
  runIdText,
  runLabel,
  repoApi,
  ctx,
}) {
  const parsedWindows = new Map();
  let needsHistoricalLookup = false;

  for (const [name, job] of jobMap.entries()) {
    // Live GitHub REST API on "Re-run failed jobs" returns reused skipped jobs
    // with started_at >= T_attempt and completed_at from the prior attempt
    // (completed_at < started_at). Skipped jobs never execute or produce artifacts.
    if (job.conclusion === 'skipped') {
      continue;
    }
    if (job.status !== 'completed') {
      continue;
    }
    const startedMs = parseIsoTimestamp(job?.started_at, `${runLabel} job "${name}".started_at`);
    const completedMs = parseIsoTimestamp(job?.completed_at, `${runLabel} job "${name}".completed_at`);
    if (completedMs < startedMs) {
      fail(
        `${runLabel} job "${name}" has completed_at (${String(job.completed_at)}) earlier than started_at (${String(job.started_at)}).`
      );
    }
    parsedWindows.set(name, {
      startedRaw: String(job.started_at),
      completedRaw: String(job.completed_at),
      startedMs,
      completedMs,
    });
    if (runAttempt === 1) {
      if (runStartedWindow.ms !== null && startedMs < runStartedWindow.ms) {
        fail(
          `${runLabel} job "${name}" (attempt 1) started_at (${String(job.started_at)}) predates verified attempt 1 run_started_at (${runStartedWindow.raw}).`
        );
      }
    } else if (job.run_attempt < runAttempt || startedMs < runStartedWindow.ms) {
      needsHistoricalLookup = true;
    }
  }

  const historicalAttempts = new Map();
  if (runAttempt > 1 && needsHistoricalLookup) {
    for (let k = 1; k < runAttempt; k++) {
      const histRun = await githubJson(`${repoApi}/actions/runs/${runIdText}/attempts/${k}`, ctx);
      if (String(histRun?.id ?? '') !== runIdText) {
        fail(`${runLabel} historical attempt ${k} lookup ID mismatch for ${runIdText}.`);
      }
      if (histRun?.run_attempt !== k) {
        fail(
          `${runLabel} historical attempt lookup mismatch for ${runIdText}: expected attempt ${k}, got ${String(histRun?.run_attempt)}.`
        );
      }
      if (histRun?.head_sha !== run.head_sha) {
        fail(
          `${runLabel} historical attempt ${k} head_sha (${String(histRun?.head_sha)}) does not match attempt ${runAttempt} (${String(run.head_sha)}).`
        );
      }
      const histStartedMs = parseIsoTimestamp(
        histRun?.run_started_at,
        `${runLabel} historical attempt ${k}.run_started_at`
      );
      const histJobs = await listPaginated(
        `${repoApi}/actions/runs/${runIdText}/attempts/${k}/jobs`,
        'jobs',
        ctx
      );
      const histJobMap = indexUniqueJobs(histJobs, {
        runIdText,
        runAttempt: k,
        runLabel: `${runLabel} historical attempt ${k}`,
      });
      historicalAttempts.set(k, {
        attempt: k,
        run: histRun,
        runStartedRaw: String(histRun.run_started_at),
        runStartedMs: histStartedMs,
        jobMap: histJobMap,
      });
    }
    for (let k = 1; k < runAttempt; k++) {
      const curr = historicalAttempts.get(k);
      const nextMs =
        k + 1 === runAttempt ? runStartedWindow.ms : historicalAttempts.get(k + 1).runStartedMs;
      const nextRaw =
        k + 1 === runAttempt ? runStartedWindow.raw : historicalAttempts.get(k + 1).runStartedRaw;
      if (curr.runStartedMs >= nextMs) {
        fail(
          `${runLabel} (${runIdText}) historical attempt ${k} run_started_at (${curr.runStartedRaw}) is not earlier than attempt ${k + 1} run_started_at (${nextRaw}).`
        );
      }
    }
  }

  const provenanceMap = new Map();
  let executedInSelectedAttempt = 0;

  for (const [name, job] of jobMap.entries()) {
    if (job.conclusion === 'skipped') {
      provenanceMap.set(name, {
        job,
        skipped: true,
        producingAttempt: null,
        window: null,
        attemptStartedWindow: null,
      });
      continue;
    }
    if (job.status !== 'completed') {
      provenanceMap.set(name, {
        job,
        skipped: false,
        producingAttempt: null,
        window: null,
        attemptStartedWindow: null,
      });
      continue;
    }
    const win = parsedWindows.get(name);
    if (
      job.run_attempt === runAttempt &&
      (runStartedWindow.ms === null || win.startedMs >= runStartedWindow.ms)
    ) {
      executedInSelectedAttempt++;
      provenanceMap.set(name, {
        job,
        skipped: false,
        producingAttempt: runAttempt,
        window: win,
        attemptStartedWindow: runStartedWindow,
      });
      continue;
    }
    if (job.conclusion !== 'success') {
      fail(
        `${runLabel} (${runIdText}, attempt ${runAttempt}) job "${name}" has non-success conclusion "${String(job.conclusion)}" with started_at (${win.startedRaw}) predating attempt ${runAttempt} run_started_at (${runStartedWindow.raw}) or lower run_attempt (${job.run_attempt}); only succeeded jobs may be reused across attempts.`
      );
    }
    const matchedAttempts = [];
    for (let k = 1; k < runAttempt; k++) {
      const hist = historicalAttempts.get(k);
      const nextStartMs =
        k + 1 === runAttempt ? runStartedWindow.ms : historicalAttempts.get(k + 1).runStartedMs;
      if (win.startedMs < hist.runStartedMs || win.startedMs >= nextStartMs) {
        continue;
      }
      if (win.completedMs > nextStartMs) {
        continue;
      }
      if (job.run_attempt < runAttempt && job.run_attempt !== k) {
        continue;
      }
      const histJob = hist.jobMap.get(name);
      if (!histJob) {
        continue;
      }
      if (
        histJob.status === 'completed' &&
        histJob.conclusion === job.conclusion &&
        histJob.run_attempt === k &&
        histJob.started_at === job.started_at &&
        histJob.completed_at === job.completed_at
      ) {
        matchedAttempts.push(hist);
      }
    }
    if (matchedAttempts.length !== 1) {
      fail(
        `${runLabel} (${runIdText}, attempt ${runAttempt}) reused job "${name}" (run_attempt=${job.run_attempt}, started_at=${win.startedRaw}, completed_at=${win.completedRaw}) did not match a unique verified historical attempt in 1..${runAttempt - 1} (matched ${matchedAttempts.length}).`
      );
    }
    const matched = matchedAttempts[0];
    provenanceMap.set(name, {
      job,
      skipped: false,
      producingAttempt: matched.attempt,
      window: win,
      attemptStartedWindow: { raw: matched.runStartedRaw, ms: matched.runStartedMs },
    });
  }

  if (executedInSelectedAttempt === 0) {
    fail(
      `${runLabel} (${runIdText}) attempt ${runAttempt} has no jobs that genuinely executed in attempt ${runAttempt} (started_at >= ${runStartedWindow.raw || 'attempt start'}).`
    );
  }

  return provenanceMap;
}

async function githubJson(url, { token, fetchImpl }) {
  const headers = {
    Accept: 'application/vnd.github+json',
    'X-GitHub-Api-Version': '2022-11-28',
  };
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetchImpl(url, {
    headers,
    signal: AbortSignal.timeout(30_000),
  });
  if (!res.ok) {
    const body = (await res.text().catch(() => '')).slice(0, 300);
    fail(`GitHub API ${res.status} for ${url}${body ? `: ${body}` : ''}`);
  }
  return res.json();
}

async function listPaginated(baseUrl, collectionKey, ctx) {
  const items = [];
  for (let page = 1; ; page++) {
    const sep = baseUrl.includes('?') ? '&' : '?';
    const data = await githubJson(`${baseUrl}${sep}per_page=100&page=${page}`, ctx);
    const batch = Array.isArray(data?.[collectionKey]) ? data[collectionKey] : null;
    if (!batch) fail(`Unexpected GitHub API payload for ${baseUrl} (missing ${collectionKey})`);
    items.push(...batch);
    if (batch.length < 100) break;
  }
  return items;
}

function indexUniqueJobs(jobs, { runIdText, runAttempt, runLabel }) {
  const byName = new Map();
  for (const job of jobs) {
    const name = String(job?.name ?? '');
    if (!name) continue;
    if (
      !Number.isSafeInteger(job?.run_attempt) ||
      job.run_attempt < 1 ||
      job.run_attempt > runAttempt
    ) {
      fail(
        `Invalid job run_attempt in ${runLabel} (${runIdText}, selected attempt ${runAttempt}): job "${name}" has run_attempt=${String(job?.run_attempt)} (expected integer in 1..${runAttempt}).`
      );
    }
    if (byName.has(name)) {
      fail(`${runLabel} (${runIdText}) has duplicate job name "${name}" in attempt ${runAttempt}.`);
    }
    byName.set(name, job);
  }
  if (byName.size === 0) {
    fail(
      `${runLabel} (${runIdText}) attempt ${runAttempt} has no jobs recorded for attempt ${runAttempt}.`
    );
  }
  return byName;
}

function resolveUniqueJobByNames(jobMap, allowedNames, slotLabel, { runIdText, runAttempt, runLabel }) {
  const matched = [];
  for (const exactName of allowedNames) {
    const found = jobMap.get(exactName);
    if (found) matched.push(found);
  }
  if (matched.length > 1) {
    fail(
      `${runLabel} (${runIdText}, attempt ${runAttempt}) has multiple conflicting jobs for ${slotLabel}: ${matched.map((j) => `"${j.name}"`).join(', ')}.`
    );
  }
  return matched[0] ?? null;
}

function assertJobAttemptOrder(edges, provenanceMap, { runIdText, runAttempt, runLabel }) {
  for (const [upstream, downstream] of edges) {
    if (!upstream || !downstream) continue;
    const upProv = provenanceMap.get(upstream.name);
    const downProv = provenanceMap.get(downstream.name);
    if (!upProv || !downProv || upProv.skipped || downProv.skipped) continue;
    if (upProv.producingAttempt === null || downProv.producingAttempt === null) continue;
    if (upProv.producingAttempt > downProv.producingAttempt) {
      fail(
        `Cross-attempt job ordering violation in ${runLabel} (${runIdText}, attempt ${runAttempt}): upstream job "${upstream.name}" (producing attempt ${upProv.producingAttempt}) is newer than downstream job "${downstream.name}" (producing attempt ${downProv.producingAttempt}).`
      );
    }
  }
}

function assertAbsentArtifacts(artifacts, forbiddenNames, { runIdText, runAttempt, runLabel, reason }) {
  for (const forbiddenName of forbiddenNames) {
    if (artifacts.some((entry) => entry?.name === forbiddenName)) {
      fail(
        `${runLabel} (${runIdText}, attempt ${runAttempt}) unexpectedly contains artifact "${forbiddenName}" even though ${reason}.`
      );
    }
  }
}

async function verifyNamedArtifact({
  artifacts,
  expectedName,
  expectedId = '',
  runIdText,
  selectedAttempt,
  producingJob,
  producingAttempt,
  producingJobWindow,
  producingAttemptStartedWindow = null,
  runStartedWindow,
  expectedHeadSha,
  repoApi,
  ctx,
  required = false,
  runLabel = 'Failed source run',
  missingHint = '',
}) {
  const matches = artifacts.filter((a) => a?.name === expectedName);
  if (matches.length > 1) {
    fail(
      `${runLabel} (${runIdText}) contains ${matches.length} "${expectedName}" artifacts (duplicate/multi-attempt artifact name collision).`
    );
  }
  const listEntry = matches[0];
  if (!listEntry) {
    if (required) {
      const suffix = missingHint ? ` ${missingHint}` : '';
      fail(`${runLabel} (${runIdText}) is missing required artifact "${expectedName}".${suffix}`);
    }
    return null;
  }
  const resolvedId = String(listEntry.id ?? '');
  if (!POSITIVE_INT_RE.test(resolvedId)) {
    fail(`Invalid artifact ID for "${expectedName}": ${resolvedId}`);
  }
  if (expectedId && resolvedId !== String(expectedId)) {
    fail(
      `Artifact "${expectedName}" resolved to ${resolvedId}, which does not match pinned artifact ID ${expectedId}.`
    );
  }
  const detail = await githubJson(`${repoApi}/actions/artifacts/${resolvedId}`, ctx);
  if (
    String(detail?.id ?? '') !== resolvedId ||
    detail?.name !== expectedName ||
    detail?.expired !== false ||
    !Number.isSafeInteger(detail?.size_in_bytes) ||
    detail.size_in_bytes <= 0 ||
    String(detail?.workflow_run?.id ?? '') !== runIdText ||
    detail?.workflow_run?.head_sha !== expectedHeadSha
  ) {
    fail(`Artifact "${expectedName}" (${resolvedId}) failed provenance verification.`);
  }
  if (
    listEntry.size_in_bytes !== undefined &&
    Number(listEntry.size_in_bytes) !== detail.size_in_bytes
  ) {
    fail(
      `Artifact "${expectedName}" (${resolvedId}) size_in_bytes differs between list (${String(listEntry.size_in_bytes)}) and detail (${String(detail.size_in_bytes)}).`
    );
  }
  const listDigest = listEntry.digest !== undefined && listEntry.digest !== null ? String(listEntry.digest) : '';
  const detailDigest = detail.digest !== undefined && detail.digest !== null ? String(detail.digest) : '';
  if (listDigest && !SHA256_DIGEST_RE.test(listDigest)) {
    fail(`Artifact "${expectedName}" (${resolvedId}) has invalid list digest: ${listDigest}.`);
  }
  if (detailDigest && !SHA256_DIGEST_RE.test(detailDigest)) {
    fail(`Artifact "${expectedName}" (${resolvedId}) has invalid detail digest: ${detailDigest}.`);
  }
  if (listDigest && detailDigest && listDigest !== detailDigest) {
    fail(
      `Artifact "${expectedName}" (${resolvedId}) has conflicting digests between list (${listDigest}) and detail (${detailDigest}).`
    );
  }
  if (
    listEntry.created_at !== undefined &&
    detail.created_at !== undefined &&
    String(listEntry.created_at) !== String(detail.created_at)
  ) {
    fail(
      `Artifact "${expectedName}" (${resolvedId}) created_at differs between list (${String(listEntry.created_at)}) and detail (${String(detail.created_at)}).`
    );
  }
  const createdAtMs = parseIsoTimestamp(
    detail.created_at,
    `artifact "${expectedName}" (${resolvedId}) created_at`
  );
  if (createdAtMs < producingJobWindow.startedMs || createdAtMs > producingJobWindow.completedMs) {
    fail(
      `Artifact "${expectedName}" (${resolvedId}) created_at=${detail.created_at} is outside producing job "${producingJob.name}" (attempt ${producingAttempt}) window [${producingJobWindow.startedRaw}, ${producingJobWindow.completedRaw}]; refusing stale or mismatched cross-attempt artifact.`
    );
  }
  const effectiveStartWindow =
    producingAttempt === selectedAttempt ? runStartedWindow : producingAttemptStartedWindow;
  if (effectiveStartWindow?.ms !== null && effectiveStartWindow?.ms !== undefined) {
    if (createdAtMs < effectiveStartWindow.ms) {
      fail(
        `Artifact "${expectedName}" (${resolvedId}) predates verified attempt ${producingAttempt} of ${runLabel} (${runIdText}) (created_at=${detail.created_at} < run_started_at=${effectiveStartWindow.raw}); refusing stale cross-attempt artifact.`
      );
    }
  }
  if (detail.updated_at !== undefined && detail.updated_at !== null && detail.updated_at !== '') {
    const updatedAtMs = parseIsoTimestamp(
      detail.updated_at,
      `artifact "${expectedName}" (${resolvedId}) updated_at`
    );
    if (updatedAtMs < createdAtMs || updatedAtMs < producingJobWindow.startedMs) {
      fail(
        `Artifact "${expectedName}" (${resolvedId}) has inconsistent updated_at=${detail.updated_at} for producing job "${producingJob.name}" attempt ${producingAttempt} (started_at=${producingJobWindow.startedRaw}, created_at=${detail.created_at}).`
      );
    }
    if (
      effectiveStartWindow?.ms !== null &&
      effectiveStartWindow?.ms !== undefined &&
      updatedAtMs < effectiveStartWindow.ms
    ) {
      fail(
        `Artifact "${expectedName}" (${resolvedId}) has updated_at=${detail.updated_at} predating verified attempt ${producingAttempt} (run_started_at=${effectiveStartWindow.raw}).`
      );
    }
  }
  return {
    id: resolvedId,
    name: expectedName,
    attempt: producingAttempt,
    size_in_bytes: detail.size_in_bytes,
    digest: detailDigest || listDigest,
    created_at: detail.created_at ?? '',
    updated_at: detail.updated_at ?? '',
  };
}

export function verifyV2ReleaseAssetsLayout(files, releaseTag) {
  if (!Array.isArray(files)) {
    fail('release-assets file list must be an array.');
  }
  const policy = v2ReleaseLinePolicy(releaseTag);
  if (!['beta', 'rc', 'stable'].includes(policy.channel) || !policy.livePublishEnabled) {
    fail(
      `v2 release-assets layout verification only supports live-enabled v2 releases, got ${releaseTag}.`
    );
  }
  const normalized = files
    .map((entry) => String(entry ?? '').trim().replace(/\\/g, '/').replace(/^\.\//, ''))
    .filter(Boolean)
    .sort();
  if (
    normalized.includes(EPHEMERAL_SLOT_KEY_FILENAME) ||
    normalized.some((name) => name.endsWith(`/${EPHEMERAL_SLOT_KEY_FILENAME}`))
  ) {
    fail(
      `release-assets-${releaseTag} contains ephemeral slot signing key (${EPHEMERAL_SLOT_KEY_FILENAME}); live v2 Beta recovery requires dual-arch production-signed slot archives. ${MINIMUM_V2_RECOVERY_CONTRACT}`
    );
  }
  const expectedMetadata = ['management.html', 'release-notes.md'];
  const expectedNative = v2NativeArchiveNames(releaseTag, v2NativePlatforms)
    .map((name) => `native/${name}`)
    .sort();
  const expectedSlot = v2SlotArchiveNames(releaseTag, v2SlotPlatforms).sort();
  const fileSet = new Set(normalized);
  const missingMetadata = expectedMetadata.filter((name) => !fileSet.has(name));
  const missingNative = expectedNative.filter((name) => !fileSet.has(name));
  const missingSlot = expectedSlot.filter((name) => !fileSet.has(name));
  if (missingNative.length > 0 || missingSlot.length > 0 || missingMetadata.length > 0) {
    const details = [];
    if (missingNative.length > 0) {
      details.push(
        `missing ${missingNative.length}/${expectedNative.length} MWN 6-platform native archive(s): ${missingNative.join(', ')}`
      );
    }
    if (missingSlot.length > 0) {
      details.push(
        `missing ${missingSlot.length}/${expectedSlot.length} dual-arch slot archive(s): ${missingSlot.join(', ')}`
      );
    }
    if (missingMetadata.length > 0) {
      details.push(`missing required release metadata file(s): ${missingMetadata.join(', ')}`);
    }
    fail(
      `Historical or incomplete release-assets-${releaseTag} fails minimum v2 Beta recovery contract (${details.join('; ')}). ${MINIMUM_V2_RECOVERY_CONTRACT}`
    );
  }
  const expectedAll = new Set([...expectedMetadata, ...expectedNative, ...expectedSlot]);
  const unexpected = normalized.filter((name) => !expectedAll.has(name));
  if (unexpected.length > 0) {
    fail(
      `release-assets-${releaseTag} contains unexpected file(s): ${unexpected.join(', ')}. ${MINIMUM_V2_RECOVERY_CONTRACT}`
    );
  }
  return {
    metadata_files: expectedMetadata,
    native_archives: expectedNative,
    slot_archives: expectedSlot,
  };
}

export async function verifyV2OciArchiveAgainstEvidence({ ociPath, role, evidence, pairing }) {
  if (role !== 'slim' && role !== 'full') {
    fail(`Invalid OCI archive role: ${String(role)}`);
  }
  if (!ociPath || !existsSync(ociPath) || !statSync(ociPath).isFile()) {
    fail(`Missing local ${role} OCI archive: ${String(ociPath)}`);
  }
  const evImg = evidence?.images?.[role];
  const pairImg = pairing?.images?.[role];
  if (!evImg || typeof evImg !== 'object') {
    fail(`candidate-evidence.json is missing images.${role}.`);
  }
  if (!pairImg || typeof pairImg !== 'object') {
    fail(`embedded-release-pairing.json is missing images.${role}.`);
  }
  if (evImg.archive !== `${role}.oci.tar`) {
    fail(`Unexpected archive filename in candidate-evidence.json for ${role}: ${String(evImg.archive)}`);
  }
  if (typeof evImg.archiveSHA256 !== 'string' || !SHA256_DIGEST_RE.test(evImg.archiveSHA256)) {
    fail(`Invalid or missing archiveSHA256 in candidate-evidence.json for ${role}.`);
  }
  if (typeof evImg.manifestDigest !== 'string' || !SHA256_DIGEST_RE.test(evImg.manifestDigest)) {
    fail(`Invalid or missing manifestDigest in candidate-evidence.json for ${role}.`);
  }
  if (evImg.manifestDigest !== pairImg.manifest_digest) {
    fail(
      `candidate-evidence.json manifestDigest (${evImg.manifestDigest}) does not match embedded-release-pairing.json (${pairImg.manifest_digest}) for ${role}.`
    );
  }
  const { size, sha256 } = await sha256FileStreaming(ociPath);
  if (size <= 0) {
    fail(`Local ${role} OCI archive is empty: ${ociPath}`);
  }
  if (sha256 !== evImg.archiveSHA256) {
    fail(
      `Local ${role} OCI archive SHA-256 mismatch: expected ${evImg.archiveSHA256}, got ${sha256}.`
    );
  }
  if (evImg.archiveSize !== undefined) {
    if (!Number.isSafeInteger(evImg.archiveSize) || evImg.archiveSize <= 0) {
      fail(`Invalid archiveSize in candidate-evidence.json for ${role}: ${String(evImg.archiveSize)}`);
    }
    if (size !== evImg.archiveSize) {
      fail(
        `Local ${role} OCI archive size mismatch: expected ${evImg.archiveSize}, got ${size}.`
      );
    }
  }
  return {
    role,
    archive_sha256: sha256,
    archive_size: size,
    manifest_digest: evImg.manifestDigest,
  };
}

export function verifyV2RecoveryCheckpointRecord(
  checkpoint,
  {
    releaseTag,
    releaseSha,
    failedRunId,
    failedRunAttempt,
    releaseAssetsArtifactId,
    releaseAssetsArtifactName,
    releaseAssetsProducerAttempt,
    recoveryCheckpointRunId,
    checkpointRunAttempt,
  }
) {
  if (!checkpoint || typeof checkpoint !== 'object' || Array.isArray(checkpoint)) {
    fail('recovery-checkpoint.json must be a JSON object.');
  }
  if (checkpoint.schema_version !== RECOVERY_CHECKPOINT_SCHEMA_VERSION) {
    fail(
      `Incompatible recovery-checkpoint.json schema_version: ${String(checkpoint.schema_version)} (expected schema_version=${RECOVERY_CHECKPOINT_SCHEMA_VERSION}; legacy schema_version=1 checkpoints are not supported).`
    );
  }
  if (typeof releaseTag !== 'string' || !releaseTag) {
    fail(`Missing or invalid expected release_tag (${String(releaseTag)}) for recovery-checkpoint.json verification.`);
  }
  if (typeof releaseSha !== 'string' || !SHA40_RE.test(releaseSha)) {
    fail(`Missing or invalid expected release_sha (${String(releaseSha)}) for recovery-checkpoint.json verification.`);
  }
  const expectedFailedRunId = String(failedRunId ?? '');
  if (!POSITIVE_INT_RE.test(expectedFailedRunId)) {
    fail(
      `Missing or invalid expected original_failed_run_id (${expectedFailedRunId}) for recovery-checkpoint.json verification.`
    );
  }
  const actualFailedRunId =
    typeof checkpoint.original_failed_run_id === 'string' ||
    Number.isSafeInteger(checkpoint.original_failed_run_id)
      ? String(checkpoint.original_failed_run_id)
      : '';
  if (!POSITIVE_INT_RE.test(actualFailedRunId) || actualFailedRunId !== expectedFailedRunId) {
    fail(
      `recovery-checkpoint.json original_failed_run_id (${String(checkpoint.original_failed_run_id)}) does not match failed_run_id (${expectedFailedRunId}).`
    );
  }
  const expectedFailedAttemptText = String(failedRunAttempt ?? '');
  if (!POSITIVE_INT_RE.test(expectedFailedAttemptText)) {
    fail(
      `Missing or invalid expected original_failed_run_attempt (${expectedFailedAttemptText}) for recovery-checkpoint.json verification.`
    );
  }
  const expectedFailedAttempt = Number(expectedFailedAttemptText);
  if (
    !Number.isSafeInteger(checkpoint.original_failed_run_attempt) ||
    checkpoint.original_failed_run_attempt < 1 ||
    checkpoint.original_failed_run_attempt !== expectedFailedAttempt
  ) {
    fail(
      `recovery-checkpoint.json original_failed_run_attempt (${String(checkpoint.original_failed_run_attempt)}) does not match expected failed_run_attempt (${expectedFailedAttempt}).`
    );
  }
  const expectedAssetsIdText = String(releaseAssetsArtifactId ?? '');
  if (!POSITIVE_INT_RE.test(expectedAssetsIdText)) {
    fail(
      `Missing or invalid expected original_release_assets_artifact_id (${expectedAssetsIdText}) for recovery-checkpoint.json verification.`
    );
  }
  const actualAssetsIdText =
    typeof checkpoint.original_release_assets_artifact_id === 'string' ||
    Number.isSafeInteger(checkpoint.original_release_assets_artifact_id)
      ? String(checkpoint.original_release_assets_artifact_id)
      : '';
  if (!POSITIVE_INT_RE.test(actualAssetsIdText) || actualAssetsIdText !== expectedAssetsIdText) {
    fail(
      `recovery-checkpoint.json original_release_assets_artifact_id (${String(checkpoint.original_release_assets_artifact_id)}) does not match expected release_assets_artifact_id (${expectedAssetsIdText}).`
    );
  }
  const expectedProducerAttemptText = String(releaseAssetsProducerAttempt ?? '');
  if (!POSITIVE_INT_RE.test(expectedProducerAttemptText)) {
    fail(
      `Missing or invalid expected original_release_assets_producer_attempt (${expectedProducerAttemptText}) for recovery-checkpoint.json verification.`
    );
  }
  const expectedProducerAttempt = Number(expectedProducerAttemptText);
  if (expectedProducerAttempt > expectedFailedAttempt) {
    fail(
      `Expected original_release_assets_producer_attempt (${expectedProducerAttempt}) exceeds original_failed_run_attempt (${expectedFailedAttempt}).`
    );
  }
  if (
    !Number.isSafeInteger(checkpoint.original_release_assets_producer_attempt) ||
    checkpoint.original_release_assets_producer_attempt < 1 ||
    checkpoint.original_release_assets_producer_attempt > checkpoint.original_failed_run_attempt ||
    checkpoint.original_release_assets_producer_attempt !== expectedProducerAttempt
  ) {
    fail(
      `recovery-checkpoint.json original_release_assets_producer_attempt (${String(checkpoint.original_release_assets_producer_attempt)}) does not match expected release_assets_producer_attempt (${expectedProducerAttempt}).`
    );
  }
  const expectedAssetsName = String(releaseAssetsArtifactName ?? '');
  const canonicalAssetsName = `release-assets-${releaseTag}-attempt-${expectedProducerAttempt}`;
  if (!expectedAssetsName || expectedAssetsName !== canonicalAssetsName) {
    fail(
      `Invalid expected original_release_assets_artifact_name (${expectedAssetsName}); expected "${canonicalAssetsName}".`
    );
  }
  if (
    typeof checkpoint.original_release_assets_artifact_name !== 'string' ||
    checkpoint.original_release_assets_artifact_name !== expectedAssetsName
  ) {
    fail(
      `recovery-checkpoint.json original_release_assets_artifact_name (${String(checkpoint.original_release_assets_artifact_name)}) does not match expected release_assets_artifact_name (${expectedAssetsName}).`
    );
  }
  const expectedCheckpointRunId = String(recoveryCheckpointRunId ?? '');
  if (!POSITIVE_INT_RE.test(expectedCheckpointRunId)) {
    fail(
      `Missing or invalid expected recovery_run_id (${expectedCheckpointRunId}) for recovery-checkpoint.json verification.`
    );
  }
  const actualCheckpointRunId =
    typeof checkpoint.recovery_run_id === 'string' ||
    Number.isSafeInteger(checkpoint.recovery_run_id)
      ? String(checkpoint.recovery_run_id)
      : '';
  if (!POSITIVE_INT_RE.test(actualCheckpointRunId) || actualCheckpointRunId !== expectedCheckpointRunId) {
    fail(
      `recovery-checkpoint.json recovery_run_id (${String(checkpoint.recovery_run_id)}) does not match recovery_checkpoint_run_id (${expectedCheckpointRunId}).`
    );
  }
  const expectedCheckpointAttemptText = String(checkpointRunAttempt ?? '');
  if (!POSITIVE_INT_RE.test(expectedCheckpointAttemptText)) {
    fail(
      `Missing or invalid expected recovery_run_attempt (${expectedCheckpointAttemptText}) for recovery-checkpoint.json verification.`
    );
  }
  if (
    !Number.isSafeInteger(checkpoint.recovery_run_attempt) ||
    checkpoint.recovery_run_attempt < 1 ||
    checkpoint.recovery_run_attempt !== Number(expectedCheckpointAttemptText)
  ) {
    fail(
      `recovery-checkpoint.json recovery_run_attempt (${String(checkpoint.recovery_run_attempt)}) does not match verified checkpoint run attempt (${expectedCheckpointAttemptText}).`
    );
  }
  if (checkpoint.release_tag !== releaseTag) {
    fail(
      `recovery-checkpoint.json release_tag (${String(checkpoint.release_tag)}) does not match ${releaseTag}.`
    );
  }
  if (checkpoint.release_sha !== releaseSha) {
    fail(
      `recovery-checkpoint.json release_sha (${String(checkpoint.release_sha)}) does not match ${releaseSha}.`
    );
  }
  for (const field of [
    'slim_digest',
    'full_digest',
    'pairing_sha256',
    'compose_sha256',
    'slim_oci_tar_sha256',
    'full_oci_tar_sha256',
  ]) {
    if (typeof checkpoint[field] !== 'string' || !SHA256_DIGEST_RE.test(checkpoint[field])) {
      fail(`recovery-checkpoint.json has invalid or missing ${field}.`);
    }
  }
  if (checkpoint.slim_digest === checkpoint.full_digest) {
    fail('recovery-checkpoint.json slim_digest and full_digest must be distinct.');
  }
  if (checkpoint.slim_oci_tar_sha256 === checkpoint.full_oci_tar_sha256) {
    fail('recovery-checkpoint.json slim_oci_tar_sha256 and full_oci_tar_sha256 must be distinct.');
  }
  for (const sizeField of ['slim_oci_tar_size', 'full_oci_tar_size']) {
    if (
      checkpoint[sizeField] !== undefined &&
      (!Number.isSafeInteger(checkpoint[sizeField]) || checkpoint[sizeField] <= 0)
    ) {
      fail(`recovery-checkpoint.json has invalid ${sizeField}: ${String(checkpoint[sizeField])}.`);
    }
  }
  return checkpoint;
}

export async function verifyV2RecoveryCheckpoint({
  checkpointDir,
  releaseTag,
  releaseSha,
  failedRunId,
  failedRunAttempt,
  releaseAssetsArtifactId,
  releaseAssetsArtifactName,
  releaseAssetsProducerAttempt,
  recoveryCheckpointRunId,
  checkpointRunAttempt,
  requireOciArchives = true,
}) {
  if (!checkpointDir || !existsSync(checkpointDir)) {
    fail(`Missing recovery checkpoint directory: ${String(checkpointDir)}`);
  }
  const checkpointPath = path.join(checkpointDir, 'recovery-checkpoint.json');
  const pairingPath = path.join(checkpointDir, v2PairingFilename);
  const composePath = path.join(checkpointDir, v2EmbeddedComposeFilename);
  const evidencePath = path.join(checkpointDir, 'candidate-evidence.json');
  for (const requiredPath of [checkpointPath, pairingPath, composePath, evidencePath]) {
    if (!existsSync(requiredPath) || !statSync(requiredPath).isFile()) {
      fail(`Recovery checkpoint directory is missing required file: ${path.basename(requiredPath)}`);
    }
  }

  const checkpoint = verifyV2RecoveryCheckpointRecord(
    JSON.parse(readFileSync(checkpointPath, 'utf8')),
    {
      releaseTag,
      releaseSha,
      failedRunId,
      failedRunAttempt,
      releaseAssetsArtifactId,
      releaseAssetsArtifactName,
      releaseAssetsProducerAttempt,
      recoveryCheckpointRunId,
      checkpointRunAttempt,
    }
  );
  const pairingFile = await sha256FileStreaming(pairingPath);
  if (pairingFile.sha256 !== checkpoint.pairing_sha256) {
    fail(
      `Recovery checkpoint pairing_sha256 mismatch: expected ${checkpoint.pairing_sha256}, got ${pairingFile.sha256}.`
    );
  }
  const pairing = JSON.parse(readFileSync(pairingPath, 'utf8'));
  validateV2Pairing(pairing, { tag: releaseTag, sourceCommit: releaseSha });
  if (pairing.images.slim.manifest_digest !== checkpoint.slim_digest) {
    fail(
      `Recovery checkpoint slim_digest (${checkpoint.slim_digest}) differs from pairing (${pairing.images.slim.manifest_digest}).`
    );
  }
  if (pairing.images.full.manifest_digest !== checkpoint.full_digest) {
    fail(
      `Recovery checkpoint full_digest (${checkpoint.full_digest}) differs from pairing (${pairing.images.full.manifest_digest}).`
    );
  }

  const composeFile = await sha256FileStreaming(composePath);
  if (composeFile.sha256 !== checkpoint.compose_sha256) {
    fail(
      `Recovery checkpoint compose_sha256 mismatch: expected ${checkpoint.compose_sha256}, got ${composeFile.sha256}.`
    );
  }
  if (pairing.compose?.sha256 !== checkpoint.compose_sha256) {
    fail(
      `Recovery checkpoint compose_sha256 (${checkpoint.compose_sha256}) differs from pairing.compose.sha256 (${String(pairing.compose?.sha256)}).`
    );
  }

  const evidence = JSON.parse(readFileSync(evidencePath, 'utf8'));
  if (evidence?.schemaVersion !== 2) {
    fail(`Recovery checkpoint candidate-evidence.json must have schemaVersion 2.`);
  }
  if (evidence?.sourceCommitClaim !== releaseSha) {
    fail(
      `Recovery checkpoint candidate-evidence.json sourceCommitClaim (${String(evidence?.sourceCommitClaim)}) differs from ${releaseSha}.`
    );
  }
  if (
    evidence?.images?.slim?.manifestDigest !== checkpoint.slim_digest ||
    evidence?.images?.full?.manifestDigest !== checkpoint.full_digest
  ) {
    fail('Recovery checkpoint manifest digests do not match candidate-evidence.json.');
  }
  if (
    evidence?.images?.slim?.archiveSHA256 !== checkpoint.slim_oci_tar_sha256 ||
    evidence?.images?.full?.archiveSHA256 !== checkpoint.full_oci_tar_sha256
  ) {
    fail('Recovery checkpoint OCI archive SHA-256 digests do not match candidate-evidence.json.');
  }
  if (
    checkpoint.slim_oci_tar_size !== undefined &&
    evidence?.images?.slim?.archiveSize !== undefined &&
    evidence.images.slim.archiveSize !== checkpoint.slim_oci_tar_size
  ) {
    fail('Recovery checkpoint slim_oci_tar_size does not match candidate-evidence.json.');
  }
  if (
    checkpoint.full_oci_tar_size !== undefined &&
    evidence?.images?.full?.archiveSize !== undefined &&
    evidence.images.full.archiveSize !== checkpoint.full_oci_tar_size
  ) {
    fail('Recovery checkpoint full_oci_tar_size does not match candidate-evidence.json.');
  }

  const ociArchives = {};
  if (requireOciArchives) {
    for (const [role, expectedSha, expectedSize] of [
      ['slim', checkpoint.slim_oci_tar_sha256, checkpoint.slim_oci_tar_size],
      ['full', checkpoint.full_oci_tar_sha256, checkpoint.full_oci_tar_size],
    ]) {
      const ociPath = path.join(checkpointDir, `${role}.oci.tar`);
      const verified = await verifyV2OciArchiveAgainstEvidence({ ociPath, role, evidence, pairing });
      if (verified.archive_sha256 !== expectedSha) {
        fail(
          `Recovery checkpoint ${role}.oci.tar SHA-256 mismatch: expected ${expectedSha}, got ${verified.archive_sha256}.`
        );
      }
      if (expectedSize !== undefined && verified.archive_size !== expectedSize) {
        fail(
          `Recovery checkpoint ${role}.oci.tar size mismatch: expected ${expectedSize}, got ${verified.archive_size}.`
        );
      }
      ociArchives[role] = verified;
    }
  }

  return {
    checkpoint,
    slim_digest: checkpoint.slim_digest,
    full_digest: checkpoint.full_digest,
    pairing_sha256: checkpoint.pairing_sha256,
    compose_sha256: checkpoint.compose_sha256,
    oci_archives: ociArchives,
  };
}

async function fetchVerifiedAttemptRun({
  repoApi,
  runIdText,
  requestedAttemptRaw,
  attemptParamName,
  runLabel,
  ctx,
}) {
  const latestRun = await githubJson(`${repoApi}/actions/runs/${runIdText}`, ctx);
  if (String(latestRun?.id ?? '') !== runIdText) {
    fail(`${runLabel} lookup ID mismatch for ${runIdText}`);
  }
  if (!Number.isSafeInteger(latestRun?.run_attempt) || latestRun.run_attempt < 1) {
    fail(`${runLabel} has invalid run_attempt: ${String(latestRun?.run_attempt)}`);
  }
  let selectedAttempt = latestRun.run_attempt;
  const requestedText = String(requestedAttemptRaw ?? '');
  if (requestedText) {
    if (!POSITIVE_INT_RE.test(requestedText)) {
      fail(`${attemptParamName} must be a positive decimal integer: ${requestedText}`);
    }
    const requestedAttempt = Number(requestedText);
    if (requestedAttempt > latestRun.run_attempt) {
      fail(
        `Requested ${attemptParamName} (${requestedAttempt}) exceeds latest run_attempt (${latestRun.run_attempt}) for ${runLabel} (${runIdText}).`
      );
    }
    selectedAttempt = requestedAttempt;
  }
  const attemptRun = await githubJson(
    `${repoApi}/actions/runs/${runIdText}/attempts/${selectedAttempt}`,
    ctx
  );
  if (String(attemptRun?.id ?? '') !== runIdText) {
    fail(`${runLabel} attempt ${selectedAttempt} lookup ID mismatch for ${runIdText}`);
  }
  if (attemptRun?.run_attempt !== selectedAttempt) {
    fail(
      `${runLabel} attempt lookup mismatch for ${runIdText}: expected attempt ${selectedAttempt}, got ${String(attemptRun?.run_attempt)}`
    );
  }
  return { latestRun, run: attemptRun, runAttempt: selectedAttempt };
}

export async function verifyV2RecoverySource({
  repository,
  releaseTag,
  releaseSha,
  failedRunId,
  failedRunAttempt = '',
  pinnedArtifactId = '',
  recoveryCheckpointRunId = '',
  checkpointRunAttempt = '',
  recoveryCheckpointAttempt = '',
  checkpointRecord = null,
  apiBase = process.env.GITHUB_API_URL || 'https://api.github.com',
  token = process.env.GH_TOKEN || process.env.GITHUB_TOKEN || '',
  fetchImpl = fetch,
} = {}) {
  if (typeof repository !== 'string' || !REPO_RE.test(repository)) {
    fail(`Invalid repository: ${String(repository)}`);
  }
  const policy = v2ReleaseLinePolicy(releaseTag);
  if (!['beta', 'rc', 'stable'].includes(policy.channel) || !policy.livePublishEnabled) {
    fail(
      `v2 recovery source verification only permits live-enabled v2 recovery, got ${releaseTag} (${policy.channel})`
    );
  }
  if (typeof releaseSha !== 'string' || !SHA40_RE.test(releaseSha)) {
    fail(`Invalid release commit SHA: ${String(releaseSha)}`);
  }
  const runIdText = String(failedRunId ?? '');
  if (!POSITIVE_INT_RE.test(runIdText)) {
    fail(`failed_run_id must be a positive decimal integer: ${runIdText}`);
  }
  if (failedRunAttempt !== '' && failedRunAttempt !== null && failedRunAttempt !== undefined) {
    if (!POSITIVE_INT_RE.test(String(failedRunAttempt))) {
      fail(`failed_run_attempt must be a positive decimal integer: ${String(failedRunAttempt)}`);
    }
  }
  if (pinnedArtifactId && !POSITIVE_INT_RE.test(String(pinnedArtifactId))) {
    fail(`artifact_id must be a positive decimal integer: ${String(pinnedArtifactId)}`);
  }
  const cpAttemptA = checkpointRunAttempt !== null && checkpointRunAttempt !== undefined ? String(checkpointRunAttempt) : '';
  const cpAttemptB = recoveryCheckpointAttempt !== null && recoveryCheckpointAttempt !== undefined ? String(recoveryCheckpointAttempt) : '';
  if (cpAttemptA && cpAttemptB && cpAttemptA !== cpAttemptB) {
    fail(
      `Conflicting checkpoint attempt parameters: checkpointRunAttempt=${cpAttemptA}, recoveryCheckpointAttempt=${cpAttemptB}.`
    );
  }
  const requestedCheckpointAttempt = cpAttemptA || cpAttemptB;
  const checkpointRunIdText = String(recoveryCheckpointRunId ?? '');
  if (requestedCheckpointAttempt && !checkpointRunIdText) {
    fail('recovery_checkpoint_attempt requires recovery_checkpoint_run_id.');
  }
  if (checkpointRunIdText) {
    if (!POSITIVE_INT_RE.test(checkpointRunIdText)) {
      fail(
        `recovery_checkpoint_run_id must be a positive decimal integer: ${checkpointRunIdText}`
      );
    }
    if (checkpointRunIdText === runIdText) {
      fail(
        `recovery_checkpoint_run_id (${checkpointRunIdText}) must reference a separate failed Recover Release Publication run, not failed_run_id (${runIdText}).`
      );
    }
    if (requestedCheckpointAttempt && !POSITIVE_INT_RE.test(requestedCheckpointAttempt)) {
      fail(
        `recovery_checkpoint_attempt must be a positive decimal integer: ${requestedCheckpointAttempt}`
      );
    }
  }

  const repoApi = `${String(apiBase).replace(/\/+$/, '')}/repos/${repository}`;
  const ctx = { token, fetchImpl };

  const { run, runAttempt } = await fetchVerifiedAttemptRun({
    repoApi,
    runIdText,
    requestedAttemptRaw: failedRunAttempt,
    attemptParamName: 'failed_run_attempt',
    runLabel: 'Failed source run',
    ctx,
  });

  if (run?.path !== '.github/workflows/release.yml' || run?.name !== 'Build and Release') {
    fail(
      `Failed source run must come from .github/workflows/release.yml (Build and Release), got ${String(run?.path)} (${String(run?.name)})`
    );
  }
  if (run?.event !== 'push') {
    fail(`Failed source run must be triggered by tag push, got event=${String(run?.event)}`);
  }
  if (run?.status !== 'completed' || !RECOVERABLE_RUN_CONCLUSIONS.includes(run?.conclusion)) {
    fail(
      `Failed source run must be completed with conclusion in [${RECOVERABLE_RUN_CONCLUSIONS.join(', ')}], got status=${String(run?.status)} conclusion=${String(run?.conclusion)}`
    );
  }
  if (run?.head_sha !== releaseSha) {
    fail(`Failed source run head_sha (${String(run?.head_sha)}) does not match ${releaseSha}`);
  }
  if (run?.head_branch && run.head_branch !== releaseTag) {
    fail(`Failed source run head_branch (${String(run.head_branch)}) does not match ${releaseTag}`);
  }
  if (
    run?.repository?.full_name !== repository ||
    run?.head_repository?.full_name !== repository
  ) {
    fail(
      `Failed source run repository mismatch (${String(run?.repository?.full_name)} / ${String(run?.head_repository?.full_name)} != ${repository})`
    );
  }
  const runStartedWindow = resolveRunAttemptWindow(run, 'Failed source run', runAttempt);

  const workflowId = String(run?.workflow_id ?? '');
  if (!POSITIVE_INT_RE.test(workflowId)) {
    fail(`Failed source run is missing workflow_id`);
  }
  const workflow = await githubJson(`${repoApi}/actions/workflows/${workflowId}`, ctx);
  if (
    workflow?.path !== '.github/workflows/release.yml' ||
    workflow?.name !== 'Build and Release' ||
    workflow?.state !== 'active'
  ) {
    fail(
      `Workflow ${workflowId} is not the active Build and Release workflow (${String(workflow?.path)} / ${String(workflow?.state)})`
    );
  }

  const jobs = await listPaginated(
    `${repoApi}/actions/runs/${runIdText}/attempts/${runAttempt}/jobs`,
    'jobs',
    ctx
  );
  const jobScope = { runIdText, runAttempt, runLabel: 'Failed source run' };
  const jobMap = indexUniqueJobs(jobs, jobScope);
  const provenanceMap = await resolveAttemptJobProvenance({
    jobMap,
    run,
    runAttempt,
    runStartedWindow,
    runIdText,
    runLabel: 'Failed source run',
    repoApi,
    ctx,
  });

  const preflight = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.preflight, 'preflight', jobScope);
  const buildAssets = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.buildAssets, 'build_release_assets', jobScope);
  const inspect = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.inspect, 'inspect_github_release', jobScope);
  const docker = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.docker, 'build_and_push_docker', jobScope);
  const packageV2 = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.packageV2, 'package_release_assets', jobScope);
  const publish = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.publish, 'publish_github_release', jobScope);
  const publishIndex = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.publishIndex, 'publish_update_index', jobScope);
  const reconcileAliases = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.reconcileAliases, 'reconcile_v2_beta_aliases', jobScope);
  const reconcileStableAliases = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.reconcileStableAliases, 'reconcile_v2_stable_aliases', jobScope);
  const promoteLatest = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.promoteLatest, 'promote_v2_github_latest', jobScope);
  const notify = resolveUniqueJobByNames(jobMap, RELEASE_WORKFLOW_JOB_NAMES.notify, 'notify_telegram', jobScope);

  if (preflight?.status !== 'completed' || preflight?.conclusion !== 'success') {
    fail(
      `Release preflight must have succeeded in ${run.conclusion} source run ${runIdText} attempt ${runAttempt} (got ${String(preflight?.status)}/${String(preflight?.conclusion)}); refusing recovery without verified preflight.`
    );
  }
  if (buildAssets?.status !== 'completed' || buildAssets?.conclusion !== 'success') {
    fail(
      `Build release assets must have succeeded in ${run.conclusion} source run ${runIdText} attempt ${runAttempt} (got ${String(buildAssets?.status)}/${String(buildAssets?.conclusion)}); refusing recovery without verified release assets. ${MINIMUM_V2_RECOVERY_CONTRACT}`
    );
  }
  if (!inspect || inspect.status !== 'completed') {
    fail(
      `Inspect GitHub Release state did not complete in ${run.conclusion} source run ${runIdText} attempt ${runAttempt}.`
    );
  }

  assertJobAttemptOrder(
    [
      [preflight, buildAssets],
      [preflight, inspect],
      [buildAssets, inspect],
      [inspect, docker],
      [buildAssets, docker],
      [docker, packageV2],
      [inspect, packageV2],
      [buildAssets, packageV2],
      [packageV2, publish],
      [docker, publish],
      [publish, publishIndex],
      [publishIndex, reconcileAliases],
      [publish, reconcileAliases],
      [publishIndex, reconcileStableAliases],
      [publish, reconcileStableAliases],
      [reconcileStableAliases, promoteLatest],
      [publishIndex, promoteLatest],
      [reconcileAliases, notify],
      [reconcileStableAliases, notify],
      [promoteLatest, notify],
      [publishIndex, notify],
    ],
    provenanceMap,
    jobScope
  );

  const eligibleDownstreamJobs = [
    inspect,
    docker,
    packageV2,
    publish,
    publishIndex,
    reconcileAliases,
    reconcileStableAliases,
    promoteLatest,
    notify,
  ].filter(Boolean);
  for (const job of eligibleDownstreamJobs) {
    if (job.status !== 'completed') {
      fail(
        `Job "${job.name}" is not completed in failed source run ${runIdText} (attempt ${runAttempt}).`
      );
    }
  }
  if (
    !eligibleDownstreamJobs.some(
      (job) =>
        RECOVERABLE_JOB_CONCLUSIONS.includes(job.conclusion) &&
        provenanceMap.get(job.name)?.producingAttempt === runAttempt
    )
  ) {
    fail(
      `Failed source run ${runIdText} (attempt ${runAttempt}, conclusion=${run.conclusion}) did not fail, time out, or get cancelled in an eligible post-build release/publish job during attempt ${runAttempt}.`
    );
  }

  const conclusionOf = (job) => (job ? String(job.conclusion ?? 'missing') : 'missing');
  const inspectConclusion = conclusionOf(inspect);
  const dockerConclusion = conclusionOf(docker);
  const packageConclusion = conclusionOf(packageV2);
  const publishConclusion = conclusionOf(publish);
  const updateIndexConclusion = conclusionOf(publishIndex);
  const aliasesConclusion = conclusionOf(reconcileAliases);
  const stableAliasesConclusion = conclusionOf(reconcileStableAliases);
  const promoteLatestConclusion = conclusionOf(promoteLatest);
  const telegramConclusion = conclusionOf(notify);
  const buildAssetsProv = provenanceMap.get(buildAssets.name);
  const dockerProv = docker ? provenanceMap.get(docker.name) : null;
  const packageProv = packageV2 ? provenanceMap.get(packageV2.name) : null;

  const artifacts = await listPaginated(
    `${repoApi}/actions/runs/${runIdText}/artifacts`,
    'artifacts',
    ctx
  );

  const releaseAssetsExpectedName = `release-assets-${releaseTag}-attempt-${buildAssetsProv.producingAttempt}`;
  const releaseAssets = await verifyNamedArtifact({
    artifacts,
    expectedName: releaseAssetsExpectedName,
    expectedId: pinnedArtifactId,
    runIdText,
    selectedAttempt: runAttempt,
    producingJob: buildAssets,
    producingAttempt: buildAssetsProv.producingAttempt,
    producingJobWindow: buildAssetsProv.window,
    producingAttemptStartedWindow: buildAssetsProv.attemptStartedWindow,
    runStartedWindow,
    expectedHeadSha: releaseSha,
    repoApi,
    ctx,
    required: true,
    runLabel: 'Failed source run',
    missingHint: MINIMUM_V2_RECOVERY_CONTRACT,
  });

  let embeddedCandidate = null;
  let embeddedOciSlim = null;
  let embeddedOciFull = null;

  if (docker && dockerConclusion !== 'skipped') {
    const dockerAttempt = dockerProv.producingAttempt;
    const dockerWindow = dockerProv.window;
    embeddedCandidate = await verifyNamedArtifact({
      artifacts,
      expectedName: `embedded-candidate-${releaseTag}-attempt-${dockerAttempt}`,
      runIdText,
      selectedAttempt: runAttempt,
      producingJob: docker,
      producingAttempt: dockerAttempt,
      producingJobWindow: dockerWindow,
      producingAttemptStartedWindow: dockerProv.attemptStartedWindow,
      runStartedWindow,
      expectedHeadSha: releaseSha,
      repoApi,
      ctx,
      required: dockerConclusion === 'success',
      runLabel: 'Failed source run',
      missingHint: `(${run.conclusion} run lacks complete verified pairing/candidate evidence.) ${MINIMUM_V2_RECOVERY_CONTRACT}`,
    });
    embeddedOciSlim = await verifyNamedArtifact({
      artifacts,
      expectedName: `embedded-oci-slim-${releaseTag}-attempt-${dockerAttempt}`,
      runIdText,
      selectedAttempt: runAttempt,
      producingJob: docker,
      producingAttempt: dockerAttempt,
      producingJobWindow: dockerWindow,
      producingAttemptStartedWindow: dockerProv.attemptStartedWindow,
      runStartedWindow,
      expectedHeadSha: releaseSha,
      repoApi,
      ctx,
      required: false,
      runLabel: 'Failed source run',
    });
    embeddedOciFull = await verifyNamedArtifact({
      artifacts,
      expectedName: `embedded-oci-full-${releaseTag}-attempt-${dockerAttempt}`,
      runIdText,
      selectedAttempt: runAttempt,
      producingJob: docker,
      producingAttempt: dockerAttempt,
      producingJobWindow: dockerWindow,
      producingAttemptStartedWindow: dockerProv.attemptStartedWindow,
      runStartedWindow,
      expectedHeadSha: releaseSha,
      repoApi,
      ctx,
      required: false,
      runLabel: 'Failed source run',
    });
    if ((embeddedOciSlim || embeddedOciFull) && !embeddedCandidate) {
      fail(
        `Failed source run (${runIdText}, attempt ${runAttempt}) has OCI archive artifact(s) without embedded-candidate-${releaseTag}-attempt-${dockerAttempt}; refusing inconsistent recovery provenance. ${MINIMUM_V2_RECOVERY_CONTRACT}`
      );
    }
    if (Boolean(embeddedOciSlim) !== Boolean(embeddedOciFull)) {
      fail(
        `Failed source run (${runIdText}, attempt ${runAttempt}) has an incomplete OCI archive set (slim=${embeddedOciSlim?.name ?? 'missing'}, full=${embeddedOciFull?.name ?? 'missing'}); refusing partial/interrupted OCI upload. ${MINIMUM_V2_RECOVERY_CONTRACT}`
      );
    }
    if (
      (dockerConclusion === 'timed_out' || dockerConclusion === 'cancelled') &&
      embeddedCandidate &&
      !(embeddedOciSlim && embeddedOciFull)
    ) {
      fail(
        `${run.conclusion} source run (${runIdText}, attempt ${runAttempt}) uploaded ${embeddedCandidate.name} without complete slim+full OCI archives before ${dockerConclusion}; refusing recovery from incomplete candidate evidence. ${MINIMUM_V2_RECOVERY_CONTRACT}`
      );
    }
    if (
      embeddedOciSlim?.digest &&
      embeddedOciFull?.digest &&
      embeddedOciSlim.digest === embeddedOciFull.digest
    ) {
      fail(
        `Failed source run (${runIdText}, attempt ${runAttempt}) has conflicting identical artifact digests for ${embeddedOciSlim.name} and ${embeddedOciFull.name}.`
      );
    }
  } else {
    assertAbsentArtifacts(
      artifacts,
      [
        `embedded-candidate-${releaseTag}-attempt-${runAttempt}`,
        `embedded-oci-slim-${releaseTag}-attempt-${runAttempt}`,
        `embedded-oci-full-${releaseTag}-attempt-${runAttempt}`,
      ],
      {
        runIdText,
        runAttempt,
        runLabel: 'Failed source run',
        reason: `job "Build and publish Docker images" did not run (${dockerConclusion})`,
      }
    );
  }

  let v2ReleaseBundle = null;
  if (packageV2 && packageConclusion !== 'skipped') {
    const packageAttempt = packageProv.producingAttempt;
    v2ReleaseBundle = await verifyNamedArtifact({
      artifacts,
      expectedName: `v2-release-bundle-${releaseTag}-attempt-${packageAttempt}`,
      runIdText,
      selectedAttempt: runAttempt,
      producingJob: packageV2,
      producingAttempt: packageAttempt,
      producingJobWindow: packageProv.window,
      producingAttemptStartedWindow: packageProv.attemptStartedWindow,
      runStartedWindow,
      expectedHeadSha: releaseSha,
      repoApi,
      ctx,
      required: packageConclusion === 'success',
      runLabel: 'Failed source run',
    });
  } else {
    assertAbsentArtifacts(
      artifacts,
      [`v2-release-bundle-${releaseTag}-attempt-${runAttempt}`],
      {
        runIdText,
        runAttempt,
        runLabel: 'Failed source run',
        reason: `job "Package v2 release assets" did not run (${packageConclusion})`,
      }
    );
  }

  const hasCompleteFailedRunOciBundle = Boolean(
    embeddedCandidate && embeddedOciSlim && embeddedOciFull
  );
  const origAllowFreshOciBuild =
    dockerConclusion !== 'success' &&
    packageConclusion !== 'success' &&
    publishConclusion !== 'success' &&
    !hasCompleteFailedRunOciBundle;

  let allowFreshOciBuild = origAllowFreshOciBuild;
  let checkpointInfo = null;

  if (checkpointRunIdText) {
    if (!origAllowFreshOciBuild) {
      fail(
        `recovery_checkpoint_run_id (${checkpointRunIdText}) may only resume a fresh-OCI recovery of a failed source run without already-verified OCI/Package/Publish evidence (got docker=${dockerConclusion}, package=${packageConclusion}, publish=${publishConclusion}, complete_oci_bundle=${hasCompleteFailedRunOciBundle}).`
      );
    }

    const { run: cpRun, runAttempt: cpRunAttempt } = await fetchVerifiedAttemptRun({
      repoApi,
      runIdText: checkpointRunIdText,
      requestedAttemptRaw: requestedCheckpointAttempt,
      attemptParamName: 'recovery_checkpoint_attempt',
      runLabel: 'Recovery checkpoint run',
      ctx,
    });

    if (
      cpRun?.path !== '.github/workflows/release-publish-recovery.yml' ||
      cpRun?.name !== 'Recover Release Publication'
    ) {
      fail(
        `Checkpoint run must come from .github/workflows/release-publish-recovery.yml (Recover Release Publication), got ${String(cpRun?.path)} (${String(cpRun?.name)})`
      );
    }
    if (cpRun?.event !== 'workflow_dispatch') {
      fail(
        `Checkpoint run must be triggered by workflow_dispatch, got event=${String(cpRun?.event)}`
      );
    }
    if (cpRun?.status !== 'completed' || !RECOVERABLE_RUN_CONCLUSIONS.includes(cpRun?.conclusion)) {
      fail(
        `Checkpoint run must be completed with conclusion in [${RECOVERABLE_RUN_CONCLUSIONS.join(', ')}], got status=${String(cpRun?.status)} conclusion=${String(cpRun?.conclusion)}`
      );
    }
    const expectedHeadBranch = policy.channel === 'beta' ? 'v2' : 'main';
    const channelLabel =
      policy.channel === 'beta' ? 'Beta' : policy.channel === 'rc' ? 'RC' : 'Stable';
    if (cpRun?.head_branch !== expectedHeadBranch) {
      fail(
        `Checkpoint run head_branch (${String(cpRun?.head_branch)}) must be ${expectedHeadBranch} for v2 ${channelLabel} recovery.`
      );
    }
    if (typeof cpRun?.head_sha !== 'string' || !SHA40_RE.test(cpRun.head_sha)) {
      fail(`Checkpoint run has invalid head_sha: ${String(cpRun?.head_sha)}`);
    }
    if (
      cpRun?.repository?.full_name !== repository ||
      cpRun?.head_repository?.full_name !== repository
    ) {
      fail(
        `Checkpoint run repository mismatch (${String(cpRun?.repository?.full_name)} / ${String(cpRun?.head_repository?.full_name)} != ${repository})`
      );
    }
    const cpStartedWindow = resolveRunAttemptWindow(cpRun, 'Recovery checkpoint run', cpRunAttempt);

    const cpWorkflowId = String(cpRun?.workflow_id ?? '');
    if (!POSITIVE_INT_RE.test(cpWorkflowId)) {
      fail('Checkpoint run is missing workflow_id.');
    }
    const cpWorkflow = await githubJson(`${repoApi}/actions/workflows/${cpWorkflowId}`, ctx);
    if (
      cpWorkflow?.path !== '.github/workflows/release-publish-recovery.yml' ||
      cpWorkflow?.name !== 'Recover Release Publication' ||
      cpWorkflow?.state !== 'active'
    ) {
      fail(
        `Workflow ${cpWorkflowId} is not the active Recover Release Publication workflow (${String(cpWorkflow?.path)} / ${String(cpWorkflow?.state)})`
      );
    }

    const cpJobs = await listPaginated(
      `${repoApi}/actions/runs/${checkpointRunIdText}/attempts/${cpRunAttempt}/jobs`,
      'jobs',
      ctx
    );
    const cpScope = {
      runIdText: checkpointRunIdText,
      runAttempt: cpRunAttempt,
      runLabel: 'Recovery checkpoint run',
    };
    const cpJobMap = indexUniqueJobs(cpJobs, cpScope);
    const cpProvenanceMap = await resolveAttemptJobProvenance({
      jobMap: cpJobMap,
      run: cpRun,
      runAttempt: cpRunAttempt,
      runStartedWindow: cpStartedWindow,
      runIdText: checkpointRunIdText,
      runLabel: 'Recovery checkpoint run',
      repoApi,
      ctx,
    });

    const cpPrepare = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.prepare, 'prepare_release', cpScope);
    const cpRecover = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.recoverV2, 'recover_v2_beta_release', cpScope);
    const cpPublishIndex = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.publishIndex, 'publish_update_index', cpScope);
    const cpAliases = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.reconcileAliases, 'reconcile_v2_beta_aliases', cpScope);
    const cpStableAliases = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.reconcileStableAliases, 'reconcile_v2_stable_aliases', cpScope);
    const cpPromoteLatest = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.promoteLatest, 'promote_v2_github_latest', cpScope);
    const cpNotify = resolveUniqueJobByNames(cpJobMap, RECOVERY_WORKFLOW_JOB_NAMES.notify, 'notify_telegram', cpScope);

    if (cpPrepare?.status !== 'completed' || cpPrepare?.conclusion !== 'success') {
      fail(
        `Validate and prepare GitHub Release must have succeeded in ${cpRun.conclusion} checkpoint run ${checkpointRunIdText} attempt ${cpRunAttempt} (got ${String(cpPrepare?.status)}/${String(cpPrepare?.conclusion)}).`
      );
    }
    if (!cpRecover || cpRecover.status !== 'completed' || cpRecover.conclusion === 'skipped') {
      fail(
        `Recover v2 Beta job did not run to completion in ${cpRun.conclusion} checkpoint run ${checkpointRunIdText} attempt ${cpRunAttempt} (got ${String(cpRecover?.status)}/${String(cpRecover?.conclusion)}).`
      );
    }

    assertJobAttemptOrder(
      [
        [cpPrepare, cpRecover],
        [cpRecover, cpPublishIndex],
        [cpPublishIndex, cpAliases],
        [cpPublishIndex, cpStableAliases],
        [cpStableAliases, cpPromoteLatest],
        [cpPublishIndex, cpPromoteLatest],
        [cpAliases, cpNotify],
        [cpStableAliases, cpNotify],
        [cpPromoteLatest, cpNotify],
        [cpPublishIndex, cpNotify],
      ],
      cpProvenanceMap,
      cpScope
    );

    const cpFailedCandidates = [
      cpRecover,
      cpPublishIndex,
      cpAliases,
      cpStableAliases,
      cpPromoteLatest,
      cpNotify,
    ].filter(Boolean);
    for (const job of cpFailedCandidates) {
      if (job.status !== 'completed') {
        fail(
          `Job "${job.name}" is not completed in checkpoint run ${checkpointRunIdText} (attempt ${cpRunAttempt}).`
        );
      }
    }
    if (
      !cpFailedCandidates.some(
        (job) =>
          RECOVERABLE_JOB_CONCLUSIONS.includes(job.conclusion) &&
          cpProvenanceMap.get(job.name)?.producingAttempt === cpRunAttempt
      )
    ) {
      fail(
        `Checkpoint run ${checkpointRunIdText} (attempt ${cpRunAttempt}, conclusion=${cpRun.conclusion}) did not fail, time out, or get cancelled in an eligible recovery or downstream publish job during attempt ${cpRunAttempt}.`
      );
    }

    const cpRecoverProv = cpProvenanceMap.get(cpRecover.name);
    const cpRecoverWindow = cpRecoverProv.window;
    const cpProducerAttempt = cpRecoverProv.producingAttempt;

    const cpArtifacts = await listPaginated(
      `${repoApi}/actions/runs/${checkpointRunIdText}/artifacts`,
      'artifacts',
      ctx
    );

    const cpMissingHint = `(${cpRun.conclusion} checkpoint run lacks complete durable checkpoint+OCI artifacts.)`;
    const checkpointMeta = await verifyNamedArtifact({
      artifacts: cpArtifacts,
      expectedName: `embedded-recovery-checkpoint-${releaseTag}-attempt-${cpProducerAttempt}`,
      runIdText: checkpointRunIdText,
      selectedAttempt: cpRunAttempt,
      producingJob: cpRecover,
      producingAttempt: cpProducerAttempt,
      producingJobWindow: cpRecoverWindow,
      producingAttemptStartedWindow: cpRecoverProv.attemptStartedWindow,
      runStartedWindow: cpStartedWindow,
      expectedHeadSha: cpRun.head_sha,
      repoApi,
      ctx,
      required: true,
      runLabel: 'Recovery checkpoint run',
      missingHint: cpMissingHint,
    });
    const checkpointOciSlim = await verifyNamedArtifact({
      artifacts: cpArtifacts,
      expectedName: `embedded-recovery-oci-slim-${releaseTag}-attempt-${cpProducerAttempt}`,
      runIdText: checkpointRunIdText,
      selectedAttempt: cpRunAttempt,
      producingJob: cpRecover,
      producingAttempt: cpProducerAttempt,
      producingJobWindow: cpRecoverWindow,
      producingAttemptStartedWindow: cpRecoverProv.attemptStartedWindow,
      runStartedWindow: cpStartedWindow,
      expectedHeadSha: cpRun.head_sha,
      repoApi,
      ctx,
      required: true,
      runLabel: 'Recovery checkpoint run',
      missingHint: cpMissingHint,
    });
    const checkpointOciFull = await verifyNamedArtifact({
      artifacts: cpArtifacts,
      expectedName: `embedded-recovery-oci-full-${releaseTag}-attempt-${cpProducerAttempt}`,
      runIdText: checkpointRunIdText,
      selectedAttempt: cpRunAttempt,
      producingJob: cpRecover,
      producingAttempt: cpProducerAttempt,
      producingJobWindow: cpRecoverWindow,
      producingAttemptStartedWindow: cpRecoverProv.attemptStartedWindow,
      runStartedWindow: cpStartedWindow,
      expectedHeadSha: cpRun.head_sha,
      repoApi,
      ctx,
      required: true,
      runLabel: 'Recovery checkpoint run',
      missingHint: cpMissingHint,
    });

    if (
      checkpointOciSlim.digest &&
      checkpointOciFull.digest &&
      checkpointOciSlim.digest === checkpointOciFull.digest
    ) {
      fail(
        `Recovery checkpoint run (${checkpointRunIdText}, attempt ${cpRunAttempt}) has conflicting identical artifact digests for ${checkpointOciSlim.name} and ${checkpointOciFull.name}.`
      );
    }

    if (checkpointRecord !== null) {
      verifyV2RecoveryCheckpointRecord(checkpointRecord, {
        releaseTag,
        releaseSha,
        failedRunId: runIdText,
        failedRunAttempt: runAttempt,
        releaseAssetsArtifactId: releaseAssets.id,
        releaseAssetsArtifactName: releaseAssets.name,
        releaseAssetsProducerAttempt: releaseAssets.attempt,
        recoveryCheckpointRunId: checkpointRunIdText,
        checkpointRunAttempt: cpProducerAttempt,
      });
    }
    allowFreshOciBuild = false;
    checkpointInfo = {
      checkpoint_run_id: checkpointRunIdText,
      checkpoint_run_attempt: cpRunAttempt,
      checkpoint_producer_attempt: cpProducerAttempt,
      checkpoint_run_conclusion: cpRun.conclusion,
      checkpoint_head_sha: cpRun.head_sha,
      checkpoint_recover_job_conclusion: conclusionOf(cpRecover),
      checkpoint_update_index_job_conclusion: conclusionOf(cpPublishIndex),
      checkpoint_aliases_job_conclusion: conclusionOf(cpAliases),
      checkpoint_stable_aliases_job_conclusion: conclusionOf(cpStableAliases),
      checkpoint_promote_latest_job_conclusion: conclusionOf(cpPromoteLatest),
      checkpoint_telegram_job_conclusion: conclusionOf(cpNotify),
      checkpoint_artifact_id: checkpointMeta.id,
      checkpoint_artifact_name: checkpointMeta.name,
      checkpoint_oci_slim_artifact_id: checkpointOciSlim.id,
      checkpoint_oci_slim_artifact_name: checkpointOciSlim.name,
      checkpoint_oci_full_artifact_id: checkpointOciFull.id,
      checkpoint_oci_full_artifact_name: checkpointOciFull.name,
    };
  }

  return {
    repository,
    release_tag: releaseTag,
    release_sha: releaseSha,
    failed_run_id: runIdText,
    failed_run_attempt: runAttempt,
    failed_run_conclusion: run.conclusion,
    run_attempt: runAttempt,
    build_assets_job_attempt: buildAssetsProv.producingAttempt,
    docker_job_attempt: dockerProv && !dockerProv.skipped ? dockerProv.producingAttempt : null,
    package_job_attempt: packageProv && !packageProv.skipped ? packageProv.producingAttempt : null,
    inspect_job_conclusion: inspectConclusion,
    docker_job_conclusion: dockerConclusion,
    package_job_conclusion: packageConclusion,
    publish_job_conclusion: publishConclusion,
    update_index_job_conclusion: updateIndexConclusion,
    aliases_job_conclusion: aliasesConclusion,
    stable_aliases_job_conclusion: stableAliasesConclusion,
    promote_latest_job_conclusion: promoteLatestConclusion,
    telegram_job_conclusion: telegramConclusion,
    release_assets_artifact_id: releaseAssets.id,
    release_assets_artifact_name: releaseAssets.name,
    release_assets_producer_attempt: releaseAssets.attempt,
    embedded_candidate_artifact_id: embeddedCandidate?.id ?? '',
    embedded_candidate_artifact_name: embeddedCandidate?.name ?? '',
    embedded_candidate_producer_attempt: embeddedCandidate?.attempt ?? null,
    embedded_oci_slim_artifact_id: embeddedOciSlim?.id ?? '',
    embedded_oci_slim_artifact_name: embeddedOciSlim?.name ?? '',
    embedded_oci_full_artifact_id: embeddedOciFull?.id ?? '',
    embedded_oci_full_artifact_name: embeddedOciFull?.name ?? '',
    release_bundle_artifact_id: v2ReleaseBundle?.id ?? '',
    release_bundle_artifact_name: v2ReleaseBundle?.name ?? '',
    has_embedded_oci_archives: Boolean(embeddedOciSlim && embeddedOciFull),
    allow_fresh_oci_build: allowFreshOciBuild,
    checkpoint_run_id: checkpointInfo?.checkpoint_run_id ?? '',
    checkpoint_run_attempt: checkpointInfo?.checkpoint_run_attempt ?? null,
    checkpoint_producer_attempt: checkpointInfo?.checkpoint_producer_attempt ?? null,
    checkpoint_run_conclusion: checkpointInfo?.checkpoint_run_conclusion ?? '',
    checkpoint_head_sha: checkpointInfo?.checkpoint_head_sha ?? '',
    checkpoint_recover_job_conclusion: checkpointInfo?.checkpoint_recover_job_conclusion ?? '',
    checkpoint_update_index_job_conclusion: checkpointInfo?.checkpoint_update_index_job_conclusion ?? '',
    checkpoint_aliases_job_conclusion: checkpointInfo?.checkpoint_aliases_job_conclusion ?? '',
    checkpoint_stable_aliases_job_conclusion: checkpointInfo?.checkpoint_stable_aliases_job_conclusion ?? '',
    checkpoint_promote_latest_job_conclusion: checkpointInfo?.checkpoint_promote_latest_job_conclusion ?? '',
    checkpoint_telegram_job_conclusion: checkpointInfo?.checkpoint_telegram_job_conclusion ?? '',
    checkpoint_artifact_id: checkpointInfo?.checkpoint_artifact_id ?? '',
    checkpoint_artifact_name: checkpointInfo?.checkpoint_artifact_name ?? '',
    checkpoint_oci_slim_artifact_id: checkpointInfo?.checkpoint_oci_slim_artifact_id ?? '',
    checkpoint_oci_slim_artifact_name: checkpointInfo?.checkpoint_oci_slim_artifact_name ?? '',
    checkpoint_oci_full_artifact_id: checkpointInfo?.checkpoint_oci_full_artifact_id ?? '',
    checkpoint_oci_full_artifact_name: checkpointInfo?.checkpoint_oci_full_artifact_name ?? '',
    minimum_recovery_contract: MINIMUM_V2_RECOVERY_CONTRACT,
  };
}

function parseCliArgs(argv) {
  const opts = {
    repository: process.env.GITHUB_REPOSITORY || '',
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--skip-oci-archives') {
      opts.skipOciArchives = true;
      continue;
    }
    const next = argv[i + 1];
    if (arg === '--repo') {
      opts.repository = next;
      i++;
    } else if (arg === '--tag') {
      opts.releaseTag = next;
      i++;
    } else if (arg === '--sha') {
      opts.releaseSha = next;
      i++;
    } else if (arg === '--failed-run-id') {
      opts.failedRunId = next;
      i++;
    } else if (arg === '--failed-run-attempt') {
      opts.failedRunAttempt = next ?? '';
      i++;
    } else if (arg === '--expected-failed-run-attempt') {
      opts.expectedFailedRunAttempt = next ?? '';
      i++;
    } else if (arg === '--expected-release-assets-artifact-id') {
      opts.expectedReleaseAssetsArtifactId = next ?? '';
      i++;
    } else if (arg === '--expected-release-assets-artifact-name') {
      opts.expectedReleaseAssetsArtifactName = next ?? '';
      i++;
    } else if (arg === '--expected-release-assets-producer-attempt') {
      opts.expectedReleaseAssetsProducerAttempt = next ?? '';
      i++;
    } else if (arg === '--artifact-id') {
      opts.pinnedArtifactId = next ?? '';
      i++;
    } else if (arg === '--recovery-checkpoint-run-id') {
      opts.recoveryCheckpointRunId = next ?? '';
      i++;
    } else if (arg === '--checkpoint-run-attempt' || arg === '--recovery-checkpoint-attempt') {
      opts.checkpointRunAttempt = next ?? '';
      i++;
    } else if (arg === '--verify-checkpoint-dir') {
      opts.verifyCheckpointDir = next;
      i++;
    } else if (arg === '--verify-release-assets-dir') {
      opts.verifyReleaseAssetsDir = next;
      i++;
    } else if (arg === '--verify-oci-archive') {
      opts.verifyOciArchive = next;
      i++;
    } else if (arg === '--role') {
      opts.role = next;
      i++;
    } else if (arg === '--evidence') {
      opts.evidencePath = next;
      i++;
    } else if (arg === '--pairing') {
      opts.pairingPath = next;
      i++;
    } else if (arg === '--api-base') {
      opts.apiBase = next;
      i++;
    } else {
      fail(`Unknown argument: ${arg}`);
    }
  }
  return opts;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const opts = parseCliArgs(process.argv.slice(2));
  Promise.resolve()
    .then(async () => {
      if (opts.verifyReleaseAssetsDir) {
        if (!existsSync(opts.verifyReleaseAssetsDir)) {
          fail(`Missing release-assets directory: ${opts.verifyReleaseAssetsDir}`);
        }
        const collectFiles = (dir, prefix = '', depth = 0) => {
          const out = [];
          for (const entry of readdirSync(dir, { withFileTypes: true })) {
            const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
            if (entry.isDirectory()) {
              if (depth === 0 && entry.name === 'native') {
                out.push(...collectFiles(path.join(dir, entry.name), rel, depth + 1));
                continue;
              }
              fail(
                `release-assets-${opts.releaseTag} contains unexpected directory "${rel}". ${MINIMUM_V2_RECOVERY_CONTRACT}`
              );
            }
            if (!entry.isFile()) {
              fail(
                `release-assets-${opts.releaseTag} contains non-file entry "${rel}". ${MINIMUM_V2_RECOVERY_CONTRACT}`
              );
            }
            out.push(rel);
          }
          return out;
        };
        const result = verifyV2ReleaseAssetsLayout(
          collectFiles(opts.verifyReleaseAssetsDir),
          opts.releaseTag
        );
        process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
        return;
      }
      if (opts.verifyCheckpointDir) {
        const result = await verifyV2RecoveryCheckpoint({
          checkpointDir: opts.verifyCheckpointDir,
          releaseTag: opts.releaseTag,
          releaseSha: opts.releaseSha,
          failedRunId: opts.failedRunId,
          failedRunAttempt: opts.expectedFailedRunAttempt,
          releaseAssetsArtifactId: opts.expectedReleaseAssetsArtifactId,
          releaseAssetsArtifactName: opts.expectedReleaseAssetsArtifactName,
          releaseAssetsProducerAttempt: opts.expectedReleaseAssetsProducerAttempt,
          recoveryCheckpointRunId: opts.recoveryCheckpointRunId,
          checkpointRunAttempt: opts.checkpointRunAttempt,
          requireOciArchives: !opts.skipOciArchives,
        });
        process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
        return;
      }
      if (opts.verifyOciArchive) {
        const evidence = JSON.parse(readFileSync(opts.evidencePath, 'utf8'));
        const pairing = JSON.parse(readFileSync(opts.pairingPath, 'utf8'));
        const result = await verifyV2OciArchiveAgainstEvidence({
          ociPath: opts.verifyOciArchive,
          role: opts.role,
          evidence,
          pairing,
        });
        process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
        return;
      }
      const result = await verifyV2RecoverySource(opts);
      process.stdout.write(`${JSON.stringify(result, null, 2)}\n`);
    })
    .catch((err) => {
      process.stderr.write(`${err?.message ?? err}\n`);
      process.exit(1);
    });
}
