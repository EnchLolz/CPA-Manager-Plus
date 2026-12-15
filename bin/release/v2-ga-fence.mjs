const fail = (message) => {
  throw new Error(message);
};

const isPlainObject = (value) =>
  typeof value === 'object' &&
  value !== null &&
  !Array.isArray(value) &&
  (Object.getPrototypeOf(value) === Object.prototype || Object.getPrototypeOf(value) === null);

export const v2StableTagPattern = /^v2\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const globalStableVersionPattern = /^v[12]\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;

export const isV2StableTag = (tag) =>
  typeof tag === 'string' && v2StableTagPattern.test(tag);

export const findPublishedV2StableRelease = (releases) => {
  if (!Array.isArray(releases)) {
    fail('GitHub Releases response must be an array');
  }
  for (const release of releases) {
    if (!isPlainObject(release)) {
      fail('GitHub Releases response entries must be plain objects');
    }
    if (typeof release.draft !== 'boolean') {
      fail('GitHub Releases response entry must include a boolean draft field');
    }
    if (typeof release.prerelease !== 'boolean') {
      fail('GitHub Releases response entry must include a boolean prerelease field');
    }
    if (release.draft) {
      if (
        release.tag_name !== null &&
        release.tag_name !== undefined &&
        typeof release.tag_name !== 'string'
      ) {
        fail('GitHub Releases response entry must include a string tag_name');
      }
      continue;
    }
    if (typeof release.tag_name !== 'string' || release.tag_name.trim() === '') {
      fail('Published GitHub Release entry must include a non-empty string tag_name');
    }
    if (!release.prerelease && isV2StableTag(release.tag_name)) {
      return release;
    }
  }
  return null;
};

export const parseStableVersionText = (text) => {
  if (typeof text !== 'string') {
    fail('Invalid pinned stable-version.txt');
  }
  const normalized = text.trimEnd();
  if (!globalStableVersionPattern.test(normalized)) {
    fail('Invalid pinned stable-version.txt');
  }
  return normalized;
};

export const validateReleaseCatalog = (catalog) => {
  if (!isPlainObject(catalog)) {
    fail('release-catalog.json must be a plain object');
  }
  for (const [key, entry] of Object.entries(catalog)) {
    if (typeof key !== 'string' || key.trim() === '') {
      fail('release-catalog.json keys must be non-empty strings');
    }
    if (!isPlainObject(entry)) {
      fail(`release-catalog.json entry for ${key} must be a plain object`);
    }
    if (
      entry.info !== undefined &&
      entry.info !== null &&
      (!isPlainObject(entry.info) ||
        (entry.info.release !== undefined &&
          entry.info.release !== null &&
          !isPlainObject(entry.info.release)))
    ) {
      fail(`release-catalog.json entry for ${key} has malformed release metadata`);
    }
  }
  return catalog;
};

export const validateWithdrawnList = (withdrawn) => {
  if (!Array.isArray(withdrawn)) {
    fail('withdrawn.json must be an array');
  }
  for (const entry of withdrawn) {
    if (typeof entry !== 'string' || entry.trim() === '') {
      fail('withdrawn.json entries must be non-empty strings');
    }
  }
  return withdrawn;
};

const findV2StableInCatalog = (catalog) => {
  for (const [key, entry] of Object.entries(catalog)) {
    if (isV2StableTag(key)) return key;
    const version = entry?.info?.release?.version;
    if (isV2StableTag(version)) return version;
  }
  return null;
};

export const evaluateV2GaFence = ({
  releases,
  stableVersion,
  releaseCatalog,
  withdrawn,
} = {}) => {
  const publishedRelease = findPublishedV2StableRelease(releases);

  if (stableVersion === undefined) {
    fail('Missing stable-version.txt state (must provide content or explicit null/absent)');
  }
  const parsedStableVersion =
    stableVersion === null ? null : parseStableVersionText(stableVersion);

  if (releaseCatalog === undefined) {
    fail('Missing release-catalog.json state (must provide object or explicit null/absent)');
  }
  const validatedCatalog =
    releaseCatalog === null ? null : validateReleaseCatalog(releaseCatalog);

  if (withdrawn === undefined) {
    fail('Missing withdrawn.json state (must provide array or explicit null/absent)');
  }
  const validatedWithdrawn =
    withdrawn === null ? null : validateWithdrawnList(withdrawn);

  const evidences = [];
  if (publishedRelease) {
    evidences.push({ source: 'github-release', tag: publishedRelease.tag_name });
  }
  if (parsedStableVersion && isV2StableTag(parsedStableVersion)) {
    evidences.push({ source: 'update-channel:stable-version.txt', tag: parsedStableVersion });
  }
  const catalogTag = validatedCatalog ? findV2StableInCatalog(validatedCatalog) : null;
  if (catalogTag) {
    evidences.push({ source: 'update-channel:release-catalog.json', tag: catalogTag });
  }
  const withdrawnTag = validatedWithdrawn ? validatedWithdrawn.find(isV2StableTag) ?? null : null;
  if (withdrawnTag) {
    evidences.push({ source: 'update-channel:withdrawn.json', tag: withdrawnTag });
  }

  return {
    gaDetected: evidences.length > 0,
    evidences,
    inspectedReleases: releases.length,
  };
};

export const assertNoV2GaEvidence = ({
  releases,
  stableVersion,
  releaseCatalog,
  withdrawn,
  context = 'main-recovery',
} = {}) => {
  if (context !== 'main-recovery' && context !== 'missing-latest') {
    fail('--context must be main-recovery or missing-latest');
  }
  const evaluation = evaluateV2GaFence({
    releases,
    stableVersion,
    releaseCatalog,
    withdrawn,
  });
  if (evaluation.gaDetected) {
    const details = evaluation.evidences.map((item) => `${item.source}=${item.tag}`).join(', ');
    const publishedRelease = evaluation.evidences.find((item) => item.source === 'github-release');
    if (context === 'missing-latest') {
      if (publishedRelease) {
        fail(
          `GitHub /releases/latest returned 404 while published v2 stable release ${publishedRelease.tag} exists; refusing to treat Latest as absent. (${details})`
        );
      }
      fail(
        `GitHub /releases/latest returned 404 while post-GA v2 evidence exists (${details}); refusing to treat Latest as absent.`
      );
    }
    if (publishedRelease) {
      fail(
        `Post-GA v1 recovery on refs/heads/main is blocked once a v2 stable release is published; use refs/heads/maint/1.14 for v1.14.z maintenance recovery. (Observed published v2 stable release: ${publishedRelease.tag}; ${details})`
      );
    }
    fail(
      `Post-GA v1 recovery on refs/heads/main is blocked once v2 GA evidence exists; use refs/heads/maint/1.14 for v1.14.z maintenance recovery. (Observed: ${details})`
    );
  }
  return {
    publishedV2StableFound: false,
    gaDetected: false,
    evidences: [],
    inspectedReleases: evaluation.inspectedReleases,
  };
};
