import { parseVersion } from './update-contract.mjs';

// Release-line policy only. Artifact/platform qualification and actual live
// publication gates remain with the existing update/release contracts.
// All v2 channels keep update-channel/stable-version.txt strictly 1.x-only.
export function v2ChannelSourcePolicy(channel) {
  if (!['beta', 'rc', 'stable'].includes(channel)) {
    throw new Error(`Unsupported v2 release channel: ${String(channel)}`);
  }
  const stable = channel === 'stable';
  return {
    channel,
    sourceRef: channel === 'beta' ? 'origin/v2' : 'origin/main',
    dispatchRef: channel === 'beta' ? 'refs/heads/v2' : 'refs/heads/main',
    livePublishEnabled: channel === 'beta' || channel === 'rc' || channel === 'stable',
    mayAdvanceGlobalStable: stable,
    advancesStableVersionTxt: false,
    advancesGithubLatest: stable,
  };
}

export function v2ReleaseLinePolicy(tag) {
  const version = parseVersion(tag);
  if (typeof tag !== 'string' || !tag.startsWith('v') || tag.includes('+') ||
      version.core[0] !== '2' || !['beta', 'rc', 'stable'].includes(version.stage)) {
    throw new Error('Expected a canonical v2 release tag');
  }
  const stage = version.stage;
  const stable = stage === 'stable';
  const sourcePolicy = v2ChannelSourcePolicy(stage);
  return {
    stage,
    channel: stage,
    sourceRef: sourcePolicy.sourceRef,
    dispatchRef: sourcePolicy.dispatchRef,
    livePublishEnabled: sourcePolicy.livePublishEnabled,
    prerelease: !stable,
    mayAdvanceGlobalStable: sourcePolicy.mayAdvanceGlobalStable,
    advancesStableVersionTxt: sourcePolicy.advancesStableVersionTxt,
    advancesGithubLatest: sourcePolicy.advancesGithubLatest,
    // Exact OCI tags are release identity; floating aliases are a later
    // promotion step, never a substitute for digest/provenance validation.
    exactTags: { slim: tag.slice(1), full: tag.slice(1) + '-full' },
    aliases: stable
      ? { slim: ['latest', 'slim', '2', version.core.slice(0, 2).join('.')], full: ['full'] }
      : stage === 'beta'
        ? { slim: ['beta'], full: ['beta-full'] }
        : { slim: [], full: [] }, // RC index/precise OCI only until aliases are explicitly agreed.
  };
}

export function assertV2ReleaseSource(tag, sourceRef) {
  const policy = v2ReleaseLinePolicy(tag);
  // Do not let a caller select an arbitrary ref that happens to share a SHA.
  if (sourceRef !== policy.sourceRef &&
      sourceRef !== 'refs/remotes/' + policy.sourceRef) {
    throw new Error('Invalid v2 release source: expected ' + policy.sourceRef);
  }
  return sourceRef;
}

export function assertV2ChannelRecoveryAllowed({ channel, eventRef, dryRun = false } = {}) {
  if (typeof dryRun !== 'boolean') {
    throw new TypeError('dryRun must be a boolean');
  }
  const policy = v2ChannelSourcePolicy(channel);
  if (eventRef !== policy.dispatchRef) {
    throw new Error(
      `v2 ${channel} recovery requires ${policy.dispatchRef}; received ${eventRef || '(empty)'}`
    );
  }
  if (!dryRun && !policy.livePublishEnabled) {
    throw new Error(
      `v2 ${channel} live recovery remains fail-closed until GA-02 live gate unlock; set dry_run=true for policy rehearsal`
    );
  }
  return policy;
}
