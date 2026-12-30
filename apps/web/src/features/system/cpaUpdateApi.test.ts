import axios, { AxiosError, type AxiosResponse } from 'axios';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  buildOfflineCPADownloadGuidance,
  CPA_RELEASES_URL,
  CPA_UPDATE_MAX_UPLOAD_BYTES,
  cpaUpdateApi,
  canPrepareCPAUpdate,
  isValidHttpsCDNPrefix,
  normalizeCPAHostPlatform,
  type CPAUpdatePhase,
  type CPAUpdateStatus,
} from './cpaUpdateApi';
import {
  mutationResult,
  observationResult,
  replacementArtifact,
  updateIntent as updateIntentFixture,
  updateStatus,
} from './cpaUpdateTestFixtures';
import type { CPAUpdateIntent } from './cpaUpdateIntentStorage';

const updateIntent = (patch: Partial<Omit<CPAUpdateIntent, 'source_mode'>> = {}) => ({
  ...updateIntentFixture(patch),
  source_mode: undefined,
});

const connection = { base: 'https://manager.test/v0/management/', key: 'test-key' };
const response = (data: unknown) => ({ data }) as AxiosResponse;
const httpError = (status: number, data: unknown) =>
  new AxiosError('private raw message', 'ERR_BAD_RESPONSE', undefined, undefined, {
    status,
    data,
  } as AxiosResponse);
const request = vi.spyOn(axios, 'request');
beforeEach(() => {
  request.mockReset();
});
afterEach(() => {
  vi.clearAllMocks();
});

describe('accepted CPA update HTTP contract', () => {
  it('preserves canonical versions from the Manager CPA contract through prepare and observation', async () => {
    const status = updateStatus({ current_version: '7.2.3', target_version: '7.3.4' });
    request.mockResolvedValueOnce(response(status));
    expect(canPrepareCPAUpdate(await cpaUpdateApi.status(connection))).toBe(true);
    const intent = updateIntent({ target_version: status.target_version });
    request.mockResolvedValueOnce(response(mutationResult('prepare', intent)));
    await cpaUpdateApi.mutate(connection, 'prepare', intent);
    expect(request.mock.calls[1][0].data).toMatchObject({ target_version: '7.3.4' });
    request.mockResolvedValueOnce(response(observationResult(intent, 'succeeded')));
    await cpaUpdateApi.observe(connection, 'prepare', intent);
    expect(request.mock.calls[2][0].params).toEqual({
      request_id: intent.request_id,
      target_version: '7.3.4',
    });
  });

  it('accepts optional release metadata fields and rejects non-string metadata in status responses', async () => {
    const status = updateStatus({
      target_version: '8.1.38',
      release_notes: '## Highlights\n* fix: retry',
      release_url: 'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.38',
      published_at: '2026-12-25T18:30:00Z',
    });
    request.mockResolvedValueOnce(response(status));
    const got = await cpaUpdateApi.status(connection);
    expect(got.release_notes).toBe(status.release_notes);
    expect(got.release_url).toBe(status.release_url);
    expect(got.published_at).toBe(status.published_at);

    request.mockResolvedValueOnce(response({ ...status, release_notes: 123 }));
    await expect(cpaUpdateApi.status(connection)).rejects.toThrow();

    request.mockResolvedValueOnce(response({ ...status, release_url: 'javascript:alert(1)' }));
    const sanitized = await cpaUpdateApi.status(connection);
    expect(sanitized.release_url).toBeUndefined();

    request.mockResolvedValueOnce(
      response({ ...status, release_url: 'data:text/html,<script>alert(1)</script>' })
    );
    const sanitizedData = await cpaUpdateApi.status(connection);
    expect(sanitizedData.release_url).toBeUndefined();
  });

  it.each([
    'v7.3.4',
    '07.3.4',
    '7.3.4-rc.1',
    '7.3.4+build',
    '7.3',
    ' 7.3.4',
    '7.3.4 ',
    '1'.repeat(93) + '.0.0',
  ])(
    'rejects noncanonical or oversized CPA target versions without a request: %s',
    async (target_version) => {
      expect(canPrepareCPAUpdate(updateStatus({ target_version }))).toBe(false);
      const intent = updateIntent({ target_version });
      await expect(cpaUpdateApi.mutate(connection, 'prepare', intent)).rejects.toMatchObject({
        code: 'invalid_request',
      });
      await expect(cpaUpdateApi.observe(connection, 'prepare', intent)).rejects.toMatchObject({
        code: 'invalid_request',
      });
      expect(request).not.toHaveBeenCalled();
    }
  );

  it('uses status GET and preserves the existing 30 second transport timeout', async () => {
    request.mockResolvedValue(response(updateStatus()));
    await cpaUpdateApi.status(connection);
    expect(request).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        url: 'https://manager.test/usage-service/runtime/updates',
        method: 'GET',
        timeout: 30_000,
        headers: { Authorization: 'Bearer test-key' },
      })
    );
    expect(request.mock.calls[0][0].data).toBeUndefined();
  });

  it('checks only through an explicit bodyless POST', async () => {
    request.mockResolvedValue(response(updateStatus()));
    await cpaUpdateApi.check(connection);
    expect(request).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        url: 'https://manager.test/usage-service/runtime/updates/check',
        method: 'POST',
      })
    );
    expect(request.mock.calls[0][0].data).toBeUndefined();
  });

  it.each(['prepare', 'activate'] as const)(
    'sends only the original three guards for %s',
    async (phase) => {
      const intent = updateIntent({ phase });
      request.mockResolvedValue(response(mutationResult(phase, intent)));
      await cpaUpdateApi.mutate(connection, phase, intent);
      expect(request.mock.calls[0][0].data).toEqual({
        request_id: intent.request_id,
        target_version: intent.target_version,
        expected_active_artifact_id: intent.expected_active_artifact_id,
      });
      expect(request.mock.calls[0][0].url?.endsWith('/' + phase)).toBe(true);
    }
  );

  it.each(['not_found', 'accepted', 'running', 'succeeded', 'failed'] as const)(
    'observes %s using only phase/request ID/target and GET',
    async (state) => {
      const intent = updateIntent();
      request.mockResolvedValue(response(observationResult(intent, state)));
      expect(await cpaUpdateApi.observe(connection, 'prepare', intent)).toMatchObject({ state });
      const config = request.mock.calls[0][0];
      expect(config.method).toBe('GET');
      expect(config.url?.endsWith('/operations/prepare')).toBe(true);
      expect(config.params).toEqual({
        request_id: intent.request_id,
        target_version: intent.target_version,
      });
      expect(config.data).toBeUndefined();
    }
  );

  it('accepts correlated durable failure evidence carried by HTTP 502', async () => {
    const intent = updateIntent();
    const failed = mutationResult('prepare', intent, {
      state: 'failed',
      failure_code: 'target_stage_corrupt',
    });
    request.mockRejectedValue(httpError(502, failed));
    expect(await cpaUpdateApi.mutate(connection, 'prepare', intent)).toEqual(failed);
  });

  it.each([
    new AxiosError('timeout of 30000ms exceeded', 'ECONNABORTED'),
    new AxiosError('Network Error', 'ERR_NETWORK'),
    httpError(502, { error: 'private raw message' }),
    httpError(503, { code: 'runtime_transport_unavailable', error: 'private raw message' }),
    httpError(404, { code: 'operation_not_found' }),
  ])('does not turn transport/HTTP errors into terminal evidence', async (error) => {
    request.mockRejectedValue(error);
    await expect(cpaUpdateApi.mutate(connection, 'prepare', updateIntent())).rejects.toMatchObject({
      kind: 'unavailable',
    });
    await expect(cpaUpdateApi.observe(connection, 'prepare', updateIntent())).rejects.toMatchObject(
      { kind: 'unavailable' }
    );
  });

  it.each([
    'stale_runtime_generation',
    'runtime_identity_mismatch',
    'operation_id_conflict',
    'active_artifact_mismatch',
    'target_version_mismatch',
    'recommendation_not_fresh',
  ])('keeps %s as a context conflict with no raw message exposure', async (code) => {
    request.mockRejectedValue(httpError(409, { code, error: 'secret /runtime/path token' }));
    await expect(cpaUpdateApi.observe(connection, 'prepare', updateIntent())).rejects.toMatchObject(
      {
        kind: 'context_changed',
        code,
        message: code,
      }
    );
  });

  it.each([
    { phase: 'activate' as CPAUpdatePhase },
    { request_id: 'someone-else' },
    { target_version: '7.3.0' },
    { expected_active_artifact_id: replacementArtifact },
    { runtime_operation_id: '' },
    { already_applied: true },
    { state: 'failed' as const, failure_code: 'raw secret with spaces' },
  ])('rejects mismatched or unreliable mutation results: %o', async (patch) => {
    request.mockResolvedValue(response(mutationResult('prepare', updateIntent(), patch)));
    await expect(cpaUpdateApi.mutate(connection, 'prepare', updateIntent())).rejects.toMatchObject({
      kind: 'unavailable',
    });
  });

  it('preserves direct already_applied, but never adopts it from observation', async () => {
    const intent = updateIntent({ phase: 'activate' });
    request.mockResolvedValueOnce(
      response(mutationResult('activate', intent, { already_applied: true }))
    );
    expect(await cpaUpdateApi.mutate(connection, 'activate', intent)).toMatchObject({
      already_applied: true,
    });
    request.mockResolvedValueOnce(
      response({ ...observationResult(intent, 'succeeded'), already_applied: true })
    );
    expect(await cpaUpdateApi.observe(connection, 'activate', intent)).not.toHaveProperty(
      'already_applied'
    );
  });

  it.each([
    { mode: 'external' as const },
    { state: 'never_checked' as const },
    { state: 'up_to_date' as const },
    { state: 'ahead_of_stable' as const },
    { state: 'unknown_version' as const },
    { state: 'unsupported' as const },
    { state: 'managed_externally' as const },
    { actionable: false },
    { stale: true },
    { last_error: 'failed' },
    { prepare_supported: false },
    { activate_supported: false },
    { target_version: undefined },
    { active_artifact_id: undefined },
    { target_version: 'latest' },
  ] satisfies Partial<CPAUpdateStatus>[])('requires every update admission fact: %o', (patch) => {
    expect(canPrepareCPAUpdate(updateStatus(patch))).toBe(false);
    expect(canPrepareCPAUpdate(updateStatus())).toBe(true);
  });

  it('rejects malformed status and untrusted request guards', async () => {
    request.mockResolvedValue(response({ ...updateStatus(), actionable: 'true' }));
    await expect(cpaUpdateApi.status(connection)).rejects.toMatchObject({ kind: 'unavailable' });
    request.mockClear();
    await expect(
      cpaUpdateApi.mutate(connection, 'prepare', updateIntent({ target_version: 'latest' }))
    ).rejects.toMatchObject({ code: 'invalid_request' });
    await expect(
      cpaUpdateApi.observe(connection, 'prepare', updateIntent({ request_id: '' }))
    ).rejects.toMatchObject({ code: 'invalid_request' });
    expect(request).not.toHaveBeenCalled();
  });

  it.each([
    { base: '', key: 'test-key' },
    { base: connection.base, key: '' },
  ])(
    'performs zero real requests when connection is incomplete (%o), including direct transport calls',
    async (incomplete) => {
      const intent = updateIntent();
      for (const call of [
        () => cpaUpdateApi.status(incomplete),
        () => cpaUpdateApi.check(incomplete),
        () => cpaUpdateApi.mutate(incomplete, 'prepare', intent),
        () => cpaUpdateApi.mutate(incomplete, 'activate', intent),
        () => cpaUpdateApi.observe(incomplete, 'prepare', intent),
      ])
        await expect(call()).rejects.toMatchObject({ kind: 'unavailable' });
      expect(request).not.toHaveBeenCalled();
    }
  );

  it('forwards cdn source_mode/cdn_prefix on prepare, streams prepareUpload, and parses observation progress', async () => {
    const intent = updateIntent({ phase: 'prepare' });
    request.mockResolvedValueOnce(response(mutationResult('prepare', intent)));
    await cpaUpdateApi.mutate(connection, 'prepare', {
      ...intent,
      source_mode: 'cdn',
      cdn_prefix: 'https://cdn.example.com/',
    });
    expect(request.mock.calls[0][0].data).toEqual({
      request_id: intent.request_id,
      target_version: intent.target_version,
      expected_active_artifact_id: intent.expected_active_artifact_id,
      source_mode: 'cdn',
      cdn_prefix: 'https://cdn.example.com/',
    });

    const archive = new Blob(['gz']);
    request.mockResolvedValueOnce(response(mutationResult('prepare', intent)));
    await cpaUpdateApi.prepareUpload(connection, intent, archive);
    expect(request.mock.calls[1][0].url?.endsWith('/prepare-upload')).toBe(true);
    expect(request.mock.calls[1][0].params).toEqual({
      request_id: intent.request_id,
      target_version: intent.target_version,
      expected_active_artifact_id: intent.expected_active_artifact_id,
    });
    expect(request.mock.calls[1][0].data).toBe(archive);

    request.mockResolvedValueOnce(
      response({
        ...observationResult(intent, 'running'),
        stage_phase: 'downloading',
        received_bytes: 512,
        total_bytes: 1024,
      })
    );
    expect(await cpaUpdateApi.observe(connection, 'prepare', intent)).toMatchObject({
      state: 'running',
      stage_phase: 'downloading',
      received_bytes: 512,
      total_bytes: 1024,
    });
  });

  it.each([
    'https://cdn.example.com/mirror/',
    'https://cdn.example.com:443/mirror',
    'https://8.8.8.8/mirror',
    'https://192.0.0.9/mirror',
    'https://[2606:4700::1111]/mirror',
  ])('accepts valid public HTTPS CDN prefix: %s', (prefix) => {
    expect(isValidHttpsCDNPrefix(prefix)).toBe(true);
  });

  it.each([
    '',
    ' https://cdn.example.com/ ',
    'http://cdn.example.com/',
    'HTTPS://cdn.example.com/',
    'https://localhost./',
    'https://x.localhost/',
    'https://127.0.0.1/',
    'https://10.0.0.1/',
    'https://172.16.0.1/',
    'https://192.168.1.1/',
    'https://100.64.1.1/',
    'https://169.254.169.254/',
    'https://198.18.0.1/',
    'https://192.0.0.1/',
    'https://2130706433/',
    'https://0x7f000001/',
    'https://127.1/',
    'https://0177.0.0.1/',
    'https://[::1]/',
    'https://[fc00::1]/',
    'https://[fe80::1%25en0]/',
    'https://[::ffff:127.0.0.1]/',
    'https://[64:ff9b::7f00:1]/',
    'https://[2001:db8::1]/',
    'https://[2002::1]/',
    'https://[3fff::1]/',
    'https://cdn.example.com:/',
    'https://cdn.example.com:0/',
    'https://cdn.example.com:65536/',
    'https://cdn.example.com/../x',
    'https://cdn.example.com/./x',
    'https://cdn.example.com/%2e/x',
    'https://cdn.example.com/a/%2f/b',
    'https://cdn.example.com/a//b',
    'https://cdn.example.com/a b',
    'https://cdn.example.com/a\\b',
    'https://cdn.example.com/?',
    'https://cdn.example.com/#',
    'https://user@cdn.example.com/',
    'https://cdn.example.com/' + 'a'.repeat(512),
  ])('rejects disallowed or malformed CDN prefix: %s', (prefix) => {
    expect(isValidHttpsCDNPrefix(prefix)).toBe(false);
  });

  it('blocks disallowed CDN prefixes, upload fallback on mutate, and empty or oversize uploads without sending a request', async () => {
    const intent = updateIntent({ phase: 'prepare' });
    await expect(
      cpaUpdateApi.mutate(connection, 'prepare', {
        ...intent,
        source_mode: 'cdn',
        cdn_prefix: 'https://198.18.0.1/',
      })
    ).rejects.toMatchObject({ kind: 'rejected', code: 'invalid_request' });
    await expect(
      cpaUpdateApi.mutate(connection, 'prepare', {
        ...intent,
        source_mode: 'upload' as 'github',
      })
    ).rejects.toMatchObject({ kind: 'rejected', code: 'invalid_request' });
    await expect(
      cpaUpdateApi.prepareUpload(connection, intent, new Blob([]))
    ).rejects.toMatchObject({ kind: 'rejected', code: 'invalid_request' });
    await expect(
      cpaUpdateApi.prepareUpload(connection, intent, {
        size: CPA_UPDATE_MAX_UPLOAD_BYTES + 1,
      } as Blob)
    ).rejects.toMatchObject({ kind: 'rejected', code: 'archive_too_large' });
    expect(request).not.toHaveBeenCalled();

    request.mockResolvedValueOnce(response(mutationResult('prepare', intent)));
    await cpaUpdateApi.prepareUpload(connection, intent, {
      size: CPA_UPDATE_MAX_UPLOAD_BYTES,
    } as Blob);
    expect(request).toHaveBeenCalledOnce();
  });

  it('maps HTTP 413 and 400 to deterministic rejected errors', async () => {
    const intent = updateIntent({ phase: 'prepare' });
    request.mockRejectedValueOnce(httpError(413, { code: 'archive_too_large' }));
    await expect(
      cpaUpdateApi.prepareUpload(connection, intent, new Blob(['gz']))
    ).rejects.toMatchObject({ kind: 'rejected', code: 'archive_too_large' });

    request.mockRejectedValueOnce(httpError(413, '<html>Entity Too Large</html>'));
    await expect(
      cpaUpdateApi.prepareUpload(connection, intent, new Blob(['gz']))
    ).rejects.toMatchObject({ kind: 'rejected', code: 'archive_too_large' });

    request.mockRejectedValueOnce(httpError(400, { code: 'invalid_request' }));
    await expect(cpaUpdateApi.mutate(connection, 'prepare', intent)).rejects.toMatchObject({
      kind: 'rejected',
      code: 'invalid_request',
    });

    request.mockRejectedValueOnce(httpError(400, {}));
    await expect(cpaUpdateApi.mutate(connection, 'prepare', intent)).rejects.toMatchObject({
      kind: 'rejected',
      code: 'invalid_request',
    });
  });

  it('parses optional baseline status and invokes POST /adopt-baseline', async () => {
    const baseline = {
      pinned_version: '6.9.26',
      pinned_artifact_id: 'sha256:' + 'f'.repeat(64),
      bundled_available: true,
      adopt_baseline_available: true,
      baseline_upgrade_available: false,
    };
    request.mockResolvedValueOnce(response(updateStatus({ baseline })));
    const parsed = await cpaUpdateApi.status(connection);
    expect(parsed.baseline).toEqual(baseline);

    const nextArtifact = 'sha256:' + 'f'.repeat(64);
    request.mockResolvedValueOnce(response({ active_artifact_id: nextArtifact, baseline }));
    const adopted = await cpaUpdateApi.adoptBaseline(connection, 'sha256:' + 'a'.repeat(64));
    expect(adopted.active_artifact_id).toBe(nextArtifact);
    expect(request).toHaveBeenLastCalledWith(
      expect.objectContaining({
        method: 'POST',
        url: 'https://manager.test/usage-service/runtime/updates/adopt-baseline',
        data: { expected_active_artifact_id: 'sha256:' + 'a'.repeat(64) },
      })
    );

    await expect(cpaUpdateApi.adoptBaseline(connection, 'bad-id')).rejects.toMatchObject({
      kind: 'rejected',
      code: 'invalid_request',
    });
  });

  it.each(['：non-latin1', 'bad\x01ctrl', 'bad\x7fdel'])(
    'classifies invalid header credential %j as unauthorized context_changed without sending an Axios request',
    async (badKey) => {
      await expect(
        cpaUpdateApi.status({ base: 'https://manager.test', key: badKey })
      ).rejects.toMatchObject({
        kind: 'context_changed',
        code: 'unauthorized',
      });
      expect(request).not.toHaveBeenCalled();
    }
  );

  it('attaches withCredentials only for exact same-origin Manager URLs when edge-auth opt-in is enabled', async () => {
    vi.stubGlobal('window', { location: new URL('https://manager.test/console') });
    vi.stubGlobal('document', {
      querySelector: (selector: string) =>
        selector === 'meta[name="cpamp-edge-auth-same-origin-cookies"]'
          ? { getAttribute: (name: string) => (name === 'content' ? 'true' : null) }
          : null,
    });
    try {
      request.mockResolvedValueOnce(response(updateStatus()));
      await cpaUpdateApi.status(connection);
      expect(request).toHaveBeenLastCalledWith(
        expect.objectContaining({
          url: 'https://manager.test/usage-service/runtime/updates',
          withCredentials: true,
          headers: expect.objectContaining({ Authorization: 'Bearer test-key' }),
        })
      );

      request.mockResolvedValueOnce(response(updateStatus()));
      await cpaUpdateApi.status({ base: 'https://other-manager.test/v0/management', key: 'test-key' });
      expect(request.mock.calls[1]?.[0]).not.toHaveProperty('withCredentials');
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe('buildOfflineCPADownloadGuidance', () => {
  it('builds GitHub direct and default mirror download URLs for linux/amd64', () => {
    const guidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'linux/amd64',
    });

    expect(guidance).toEqual({
      releasesUrl: CPA_RELEASES_URL,
      matchedFilename: 'CLIProxyAPI_8.1.18_linux_amd64.tar.gz',
      matchedPlatform: 'linux/amd64',
      directDownloadUrl:
        'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz',
      mirrorDownloadUrl:
        'https://ghfast.top/https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz',
      mirrorHost: 'ghfast.top',
      activeMirrorPrefix: 'https://ghfast.top/',
      customPrefixInvalid: false,
      expectedPattern: 'CLIProxyAPI_8.1.18_linux_amd64.tar.gz',
    });
  });

  it('uses aarch64 archive naming for linux/arm64 and prefers valid custom selectedCdnPrefix', () => {
    const guidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'linux/arm64',
      cdnPresets: ['https://gh-proxy.com/'],
      selectedCdnPrefix: '  https://mirror.example.com/gh///  ',
    });

    expect(guidance).toEqual({
      releasesUrl: CPA_RELEASES_URL,
      matchedFilename: 'CLIProxyAPI_8.1.18_linux_aarch64.tar.gz',
      matchedPlatform: 'linux/arm64',
      directDownloadUrl:
        'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_aarch64.tar.gz',
      mirrorDownloadUrl:
        'https://mirror.example.com/gh/https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_aarch64.tar.gz',
      mirrorHost: 'mirror.example.com',
      activeMirrorPrefix: 'https://mirror.example.com/gh/',
      customPrefixInvalid: false,
      expectedPattern: 'CLIProxyAPI_8.1.18_linux_aarch64.tar.gz',
    });

    const aliasGuidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'LINUX/AARCH64',
    });
    expect(aliasGuidance.matchedPlatform).toBe('linux/arm64');
    expect(aliasGuidance.matchedFilename).toBe('CLIProxyAPI_8.1.18_linux_aarch64.tar.gz');
  });

  it('fails closed on invalid non-empty selectedCdnPrefix and falls back to first valid preset only when empty', () => {
    const invalidCustomGuidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://cdn.example.org/'],
      selectedCdnPrefix: 'https://127.0.0.1/',
    });
    expect(invalidCustomGuidance.directDownloadUrl).toBe(
      'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz'
    );
    expect(invalidCustomGuidance.mirrorDownloadUrl).toBe('');
    expect(invalidCustomGuidance.mirrorHost).toBe('');
    expect(invalidCustomGuidance.activeMirrorPrefix).toBe('');
    expect(invalidCustomGuidance.customPrefixInvalid).toBe(true);

    const presetFallbackGuidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://cdn.example.org/'],
      selectedCdnPrefix: '   ',
    });
    expect(presetFallbackGuidance.mirrorDownloadUrl).toBe(
      'https://cdn.example.org/https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz'
    );
    expect(presetFallbackGuidance.mirrorHost).toBe('cdn.example.org');
    expect(presetFallbackGuidance.activeMirrorPrefix).toBe('https://cdn.example.org/');
    expect(presetFallbackGuidance.customPrefixInvalid).toBe(false);

    const noMirrorGuidance = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://192.168.1.10/'],
      selectedCdnPrefix: '',
    });
    expect(noMirrorGuidance.directDownloadUrl).toBe(
      'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz'
    );
    expect(noMirrorGuidance.mirrorDownloadUrl).toBe('');
    expect(noMirrorGuidance.mirrorHost).toBe('');
    expect(noMirrorGuidance.activeMirrorPrefix).toBe('');
    expect(noMirrorGuidance.customPrefixInvalid).toBe(false);
  });

  it('returns air-gapped fallback patterns and Releases URL when targetVersion or hostPlatform is missing or invalid', () => {
    const airGappedArm64 = buildOfflineCPADownloadGuidance({
      targetVersion: undefined,
      hostPlatform: 'linux/arm64',
    });
    expect(airGappedArm64).toEqual({
      releasesUrl: CPA_RELEASES_URL,
      matchedFilename: '',
      matchedPlatform: 'linux/arm64',
      directDownloadUrl: '',
      mirrorDownloadUrl: '',
      mirrorHost: '',
      activeMirrorPrefix: '',
      customPrefixInvalid: false,
      expectedPattern: 'CLIProxyAPI_<version>_linux_aarch64.tar.gz',
    });

    const unknownPlatform = buildOfflineCPADownloadGuidance({
      targetVersion: '8.1.18',
      hostPlatform: undefined,
    });
    expect(unknownPlatform).toEqual({
      releasesUrl: CPA_RELEASES_URL,
      matchedFilename: '',
      matchedPlatform: '',
      directDownloadUrl: '',
      mirrorDownloadUrl: '',
      mirrorHost: '',
      activeMirrorPrefix: '',
      customPrefixInvalid: false,
      expectedPattern: 'CLIProxyAPI_8.1.18_linux_<amd64|aarch64>.tar.gz',
    });
    for (const invalidVersion of ['v8.1.18', '8.1.18-beta.1', '08.1.18', '../evil']) {
      const invalidGuidance = buildOfflineCPADownloadGuidance({
        targetVersion: invalidVersion,
        hostPlatform: 'linux/amd64',
      });
      expect(invalidGuidance.matchedFilename).toBe('');
      expect(invalidGuidance.directDownloadUrl).toBe('');
      expect(invalidGuidance.mirrorDownloadUrl).toBe('');
      expect(invalidGuidance.expectedPattern).toBe('CLIProxyAPI_<version>_linux_amd64.tar.gz');
      expect(invalidGuidance.releasesUrl).toBe(CPA_RELEASES_URL);
    }
  });

  it('normalizes all 6 platforms and maps macOS/Windows/Linux offline CPA archive guidance', () => {
    expect(normalizeCPAHostPlatform('linux/x64')).toBe('linux/amd64');
    expect(normalizeCPAHostPlatform('linux/aarch64')).toBe('linux/arm64');
    expect(normalizeCPAHostPlatform('darwin/x86_64')).toBe('darwin/amd64');
    expect(normalizeCPAHostPlatform('darwin/x64')).toBe('darwin/amd64');
    expect(normalizeCPAHostPlatform('darwin/aarch64')).toBe('darwin/arm64');
    expect(normalizeCPAHostPlatform('windows/x86_64')).toBe('windows/amd64');
    expect(normalizeCPAHostPlatform('windows/x64')).toBe('windows/amd64');
    expect(normalizeCPAHostPlatform('windows/aarch64')).toBe('windows/arm64');

    const cases: Array<{ platform: string; suffix: string }> = [
      { platform: 'linux/amd64', suffix: 'linux_amd64.tar.gz' },
      { platform: 'linux/arm64', suffix: 'linux_aarch64.tar.gz' },
      { platform: 'darwin/amd64', suffix: 'darwin_amd64.tar.gz' },
      { platform: 'darwin/arm64', suffix: 'darwin_aarch64.tar.gz' },
      { platform: 'windows/amd64', suffix: 'windows_amd64.zip' },
      { platform: 'windows/arm64', suffix: 'windows_aarch64.zip' },
    ];

    for (const { platform, suffix } of cases) {
      const guidance = buildOfflineCPADownloadGuidance({
        targetVersion: '8.1.29',
        hostPlatform: platform,
      });
      expect(guidance.matchedPlatform).toBe(platform);
      expect(guidance.matchedFilename).toBe(`CLIProxyAPI_8.1.29_${suffix}`);
      expect(guidance.expectedPattern).toBe(`CLIProxyAPI_8.1.29_${suffix}`);
      expect(guidance.directDownloadUrl).toBe(
        `https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.29/CLIProxyAPI_8.1.29_${suffix}`
      );

      const airGapped = buildOfflineCPADownloadGuidance({
        targetVersion: undefined,
        hostPlatform: platform,
      });
      expect(airGapped.matchedFilename).toBe('');
      expect(airGapped.expectedPattern).toBe(`CLIProxyAPI_<version>_${suffix}`);
    }
  });
});
