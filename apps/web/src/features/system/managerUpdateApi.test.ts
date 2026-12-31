import axios, { type AxiosResponse } from 'axios';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  activateManagerSlot,
  buildOfflineSlotDownloadGuidance,
  CPAMP_RELEASES_URL,
  deleteManagerStagedSlot,
  fetchManagerUpdateStatus,
  findMatchedSlotAsset,
  normalizeHostPlatform,
  prepareManagerSlot,
  rollbackManagerSlot,
  uploadManagerSlot,
  type ReleaseInfo,
  type SlotAsset,
} from './managerUpdateApi';
import { EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME } from '@/utils/edgeAuthCookies';

const response = (data: unknown, status = 200) => ({ data, status }) as AxiosResponse;

const statusDoc = {
  schema_version: 2,
  current_version: '2.0.0',
  deployment_variant: 'docker-full',
  can_apply_update: true,
  can_stage: true,
  can_activate: true,
  can_rollback: false,
  slots: [],
};

function stubBrowser(origin: string, metaContent: string | null) {
  vi.stubGlobal('window', { location: new URL(origin) });
  vi.stubGlobal('document', {
    querySelector: (selector: string) =>
      selector === `meta[name="${EDGE_AUTH_SAME_ORIGIN_COOKIES_META_NAME}"]` &&
      metaContent !== null
        ? { getAttribute: (name: string) => (name === 'content' ? metaContent : null) }
        : null,
  });
}

const axiosStatusError = (status: number, data: unknown = {}) =>
  Object.assign(new Error(`Request failed with status ${status}`), {
    isAxiosError: true,
    response: { status, data },
  });

describe('managerUpdateApi async activation contract', () => {
  const requestSpy = vi.spyOn(axios, 'request');

  beforeEach(() => {
    requestSpy.mockReset();
    stubBrowser('https://manager.test', null);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('maps status-only failures: 504 to gateway_timeout, 502/503 to launcher_unavailable, 413 to archive_too_large', async () => {
    requestSpy.mockRejectedValueOnce(axiosStatusError(504));
    await expect(
      deleteManagerStagedSlot('https://manager.test', 'admin-secret', 'v2.0.0-beta.2')
    ).rejects.toMatchObject({ code: 'gateway_timeout', httpStatus: 504 });

    requestSpy.mockRejectedValueOnce(axiosStatusError(502));
    await expect(
      deleteManagerStagedSlot('https://manager.test', 'admin-secret', 'v2.0.0-beta.2')
    ).rejects.toMatchObject({ code: 'launcher_unavailable', httpStatus: 502 });

    requestSpy.mockRejectedValueOnce(axiosStatusError(503));
    await expect(
      deleteManagerStagedSlot('https://manager.test', 'admin-secret', 'v2.0.0-beta.2')
    ).rejects.toMatchObject({ code: 'launcher_unavailable', httpStatus: 503 });

    requestSpy.mockRejectedValueOnce(axiosStatusError(413));
    await expect(
      prepareManagerSlot('https://manager.test', 'admin-secret', {
        version: 'v2.0.0-beta.2',
        source: 'github',
      })
    ).rejects.toMatchObject({ code: 'archive_too_large', httpStatus: 413 });

    requestSpy.mockRejectedValueOnce(axiosStatusError(504, { code: 'slot_busy', message: 'busy' }));
    await expect(
      prepareManagerSlot('https://manager.test', 'admin-secret', {
        version: 'v2.0.0-beta.2',
        source: 'github',
      })
    ).rejects.toMatchObject({ code: 'slot_busy', httpStatus: 504 });

    requestSpy.mockRejectedValueOnce(
      axiosStatusError(503, {
        code: 'database_maintenance_active',
        message: 'Database index optimization is in progress.',
      })
    );
    await expect(
      prepareManagerSlot('https://manager.test', 'admin-secret', {
        version: 'v2.0.0-beta.2',
        source: 'github',
      })
    ).rejects.toMatchObject({
      code: 'database_maintenance_active',
      messageText: 'Database index optimization is in progress.',
      httpStatus: 503,
    });

    requestSpy.mockRejectedValueOnce(
      axiosStatusError(
        503,
        JSON.stringify({
          code: 'database_maintenance_active',
          error: 'Optimizing indexes',
        })
      )
    );
    await expect(
      deleteManagerStagedSlot('https://manager.test', 'admin-secret', 'v2.0.0-beta.2')
    ).rejects.toMatchObject({
      code: 'database_maintenance_active',
      messageText: 'Optimizing indexes',
      httpStatus: 503,
    });
  });

  it('appends encoded attempt_id when fetching status with an attempt filter', async () => {
    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await fetchManagerUpdateStatus(
      'https://manager.test',
      'admin-secret',
      undefined,
      'attempt-0123456789abcdef'
    );
    expect(requestSpy.mock.calls[0]?.[0]).toMatchObject({
      url: 'https://manager.test/usage-service/updates?attempt_id=attempt-0123456789abcdef',
      method: 'GET',
    });

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await fetchManagerUpdateStatus('https://manager.test', 'admin-secret', undefined, '  ');
    expect(requestSpy.mock.calls[1]?.[0]).toMatchObject({
      url: 'https://manager.test/usage-service/updates',
    });
  });

  it('sends async_v1 activate payload with 60s timeout and validates the 202 response', async () => {
    const operation = {
      attempt_id: 'attempt-0123456789abcdef',
      target_version: 'v2.0.0-beta.2',
      phase: 'accepted',
      revision: 1,
      started_at: '2026-12-20T10:00:00Z',
      phase_started_at: '2026-12-20T10:00:00Z',
      updated_at: '2026-12-20T10:00:00Z',
    };
    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'async_v1',
          phase: 'accepted',
          operation,
        },
        202
      )
    );
    const accepted = await activateManagerSlot(
      'https://manager.test',
      'admin-secret',
      'v2.0.0-beta.2',
      'attempt-0123456789abcdef',
      undefined,
      { asyncMode: true }
    );
    expect(requestSpy.mock.calls[0]?.[0]).toMatchObject({
      url: 'https://manager.test/usage-service/updates/slot/activate',
      method: 'POST',
      timeout: 60_000,
      data: {
        version: 'v2.0.0-beta.2',
        attempt_id: 'attempt-0123456789abcdef',
        activation_mode: 'async_v1',
      },
    });
    expect(accepted).toMatchObject({
      accepted: true,
      target_version: 'v2.0.0-beta.2',
      attempt_id: 'attempt-0123456789abcdef',
      activation_mode: 'async_v1',
      phase: 'accepted',
      operation,
    });

    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'sync',
        },
        202
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 202 });

    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-ffffffffffffffff',
          activation_mode: 'async_v1',
        },
        202
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 202 });

    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'async_v1',
        },
        201
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 201 });
  });

  it('rejects mismatched async_v1 target_version and operation fields as invalid_response without retrying', async () => {
    const validOperation = {
      attempt_id: 'attempt-0123456789abcdef',
      target_version: 'v2.0.0-beta.2',
      phase: 'accepted',
      revision: 1,
      started_at: '2026-12-20T10:00:00Z',
      phase_started_at: '2026-12-20T10:00:00Z',
      updated_at: '2026-12-20T10:00:00Z',
    };

    requestSpy.mockClear();
    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.3',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'async_v1',
          operation: validOperation,
        },
        202
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 202 });
    expect(requestSpy).toHaveBeenCalledTimes(1);

    requestSpy.mockClear();
    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'async_v1',
          operation: { ...validOperation, attempt_id: 'attempt-ffffffffffffffff' },
        },
        202
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 202 });
    expect(requestSpy).toHaveBeenCalledTimes(1);

    requestSpy.mockClear();
    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
          activation_mode: 'async_v1',
          operation: { ...validOperation, target_version: 'v2.0.0-beta.3' },
        },
        202
      )
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_response', httpStatus: 202 });
    expect(requestSpy).toHaveBeenCalledTimes(1);
  });

  it('never retries async_v1 activation through the legacy unknown-field fallback', async () => {
    requestSpy.mockRejectedValueOnce(
      axiosStatusError(400, {
        code: 'invalid_request',
        message: 'invalid json request body: unknown field "activation_mode"',
      })
    );
    await expect(
      activateManagerSlot(
        'https://manager.test',
        'admin-secret',
        'v2.0.0-beta.2',
        'attempt-0123456789abcdef',
        undefined,
        { asyncMode: true }
      )
    ).rejects.toMatchObject({ code: 'invalid_request', httpStatus: 400 });
    expect(requestSpy).toHaveBeenCalledTimes(1);
  });

  it('keeps the legacy sync activate path unchanged when asyncMode is not enabled', async () => {
    requestSpy.mockResolvedValueOnce(
      response(
        {
          accepted: true,
          target_version: 'v2.0.0-beta.2',
          attempt_id: 'attempt-0123456789abcdef',
        },
        202
      )
    );
    await activateManagerSlot(
      'https://manager.test',
      'admin-secret',
      'v2.0.0-beta.2',
      'attempt-0123456789abcdef'
    );
    expect(requestSpy.mock.calls[0]?.[0]).toMatchObject({
      timeout: 180_000,
      data: { version: 'v2.0.0-beta.2', attempt_id: 'attempt-0123456789abcdef' },
    });
    expect(requestSpy.mock.calls[0]?.[0]).not.toMatchObject({
      data: expect.objectContaining({ activation_mode: expect.anything() }),
    });
  });
});

describe('managerUpdateApi edge-auth cookie opt-in', () => {
  const requestSpy = vi.spyOn(axios, 'request');

  beforeEach(() => {
    requestSpy.mockReset();
    stubBrowser('https://manager.test', null);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  it('keeps withCredentials omitted when opt-in is off and preserves Bearer headers', async () => {
    requestSpy.mockResolvedValue(response(statusDoc));
    await fetchManagerUpdateStatus('https://manager.test/console/api/v2/cpamp', 'admin-secret');

    expect(requestSpy).toHaveBeenCalledOnce();
    expect(requestSpy.mock.calls[0]?.[0]).toMatchObject({
      url: 'https://manager.test/console/api/v2/cpamp/usage-service/updates',
      headers: { Authorization: 'Bearer admin-secret' },
    });
    expect(requestSpy.mock.calls[0]?.[0]).not.toHaveProperty('withCredentials');
  });

  it('attaches withCredentials only for exact same-origin targets when opt-in is enabled across all slot endpoints', async () => {
    stubBrowser('https://manager.test', 'true');

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await fetchManagerUpdateStatus('/console/api/v2/cpamp', 'admin-secret');
    expect(requestSpy.mock.calls[0]?.[0]).toMatchObject({
      withCredentials: true,
      headers: { Authorization: 'Bearer admin-secret' },
    });

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await prepareManagerSlot('/console/api/v2/cpamp', 'admin-secret', {
      version: '2.1.0',
      source: 'github',
    });
    expect(requestSpy.mock.calls[1]?.[0]).toMatchObject({ withCredentials: true });

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await uploadManagerSlot(
      '/console/api/v2/cpamp',
      'admin-secret',
      '2.1.0',
      new Blob(['tar.gz'])
    );
    expect(requestSpy.mock.calls[2]?.[0]).toMatchObject({ withCredentials: true });

    requestSpy.mockResolvedValueOnce(
      response({ accepted: true, target_version: '2.1.0', attempt_id: 'attempt-1' }, 202)
    );
    await activateManagerSlot('/console/api/v2/cpamp', 'admin-secret', '2.1.0', 'attempt-1');
    expect(requestSpy.mock.calls[3]?.[0]).toMatchObject({ withCredentials: true });

    requestSpy.mockResolvedValueOnce(
      response({ accepted: true, target_version: '2.0.0', attempt_id: 'attempt-2' }, 202)
    );
    await rollbackManagerSlot('/console/api/v2/cpamp', 'admin-secret', 'slot-a', 'attempt-2');
    expect(requestSpy.mock.calls[4]?.[0]).toMatchObject({ withCredentials: true });

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await deleteManagerStagedSlot('/console/api/v2/cpamp', 'admin-secret', '2.1.0');
    expect(requestSpy.mock.calls[5]?.[0]).toMatchObject({ withCredentials: true });

    requestSpy.mockResolvedValueOnce(response(statusDoc));
    await fetchManagerUpdateStatus('https://other-host.test/console/api/v2/cpamp', 'admin-secret');
    expect(requestSpy.mock.calls[6]?.[0]).not.toHaveProperty('withCredentials');
  });
});

const makeReleaseInfo = (version: string, slotAssets: SlotAsset[]): ReleaseInfo => ({
  schema_version: 2,
  release: { version, stage: 'beta', source_commit: 'a'.repeat(40) },
  content: { summary: { en: 'Summary' }, notes: {} },
  update: {
    breaking: false,
    migration_required: false,
    minimum_direct_upgrade_version: null,
    upgrade_guide_url: '',
  },
  distribution: {
    docker: { version_tag: version.replace(/^v/, ''), images: [] },
    native: { assets: [] },
    slot: { assets: slotAssets },
  },
  compatibility: { minimum_cpa_version: null },
});

describe('buildOfflineSlotDownloadGuidance', () => {
  const amd64Asset: SlotAsset = {
    name: 'cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz',
    platform: 'linux/amd64',
    sha256: 'sha256:' + 'a'.repeat(64),
    size: 12 * 1024 * 1024,
    min_base_epoch: 1,
    schema_generation: 1,
  };
  const arm64Asset: SlotAsset = {
    name: 'cpamp-slot_v2.0.0-beta.3_linux_arm64.tar.gz',
    platform: 'linux/arm64',
    sha256: 'sha256:' + 'b'.repeat(64),
    size: 11 * 1024 * 1024,
    min_base_epoch: 1,
    schema_generation: 1,
  };

  it('builds GitHub direct and default mirror download URLs for matched linux/amd64 asset', () => {
    const info = makeReleaseInfo('v2.0.0-beta.3', [amd64Asset, arm64Asset]);
    const guidance = buildOfflineSlotDownloadGuidance({
      info,
      matchedSlotAsset: amd64Asset,
      hostPlatform: 'linux/amd64',
    });

    expect(guidance).toEqual({
      releasesUrl: CPAMP_RELEASES_URL,
      matchedFilename: 'cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz',
      matchedPlatform: 'linux/amd64',
      matchedSize: 12 * 1024 * 1024,
      directDownloadUrl:
        'https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz',
      mirrorDownloadUrl:
        'https://ghfast.top/https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz',
      mirrorHost: 'ghfast.top',
      activeMirrorPrefix: 'https://ghfast.top/',
      customPrefixInvalid: false,
      expectedPattern: 'cpamp-slot_<version>_linux_amd64.tar.gz',
    });
  });

  it('prefers valid custom selectedCdnPrefix over presets for matched linux/arm64 asset', () => {
    const info = makeReleaseInfo('v2.0.0-beta.3', [amd64Asset, arm64Asset]);
    const guidance = buildOfflineSlotDownloadGuidance({
      info,
      matchedSlotAsset: arm64Asset,
      hostPlatform: 'linux/arm64',
      cdnPresets: ['https://gh-proxy.com/'],
      selectedCdnPrefix: '  https://mirror.example.com/gh///  ',
    });

    expect(guidance.matchedFilename).toBe('cpamp-slot_v2.0.0-beta.3_linux_arm64.tar.gz');
    expect(guidance.matchedPlatform).toBe('linux/arm64');
    expect(guidance.matchedSize).toBe(11 * 1024 * 1024);
    expect(guidance.directDownloadUrl).toBe(
      'https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/cpamp-slot_v2.0.0-beta.3_linux_arm64.tar.gz'
    );
    expect(guidance.mirrorDownloadUrl).toBe(
      'https://mirror.example.com/gh/https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/cpamp-slot_v2.0.0-beta.3_linux_arm64.tar.gz'
    );
    expect(guidance.mirrorHost).toBe('mirror.example.com');
    expect(guidance.activeMirrorPrefix).toBe('https://mirror.example.com/gh/');
    expect(guidance.customPrefixInvalid).toBe(false);
    expect(guidance.expectedPattern).toBe('cpamp-slot_<version>_linux_arm64.tar.gz');
  });

  it('fails closed on invalid non-empty selectedCdnPrefix and falls back to first valid preset only when empty', () => {
    const info = makeReleaseInfo('v2.0.0-beta.3', [amd64Asset]);
    const invalidCustomGuidance = buildOfflineSlotDownloadGuidance({
      info,
      matchedSlotAsset: amd64Asset,
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://cdn.example.org/'],
      selectedCdnPrefix: 'https://127.0.0.1/',
    });
    expect(invalidCustomGuidance.directDownloadUrl).not.toBe('');
    expect(invalidCustomGuidance.mirrorDownloadUrl).toBe('');
    expect(invalidCustomGuidance.mirrorHost).toBe('');
    expect(invalidCustomGuidance.activeMirrorPrefix).toBe('');
    expect(invalidCustomGuidance.customPrefixInvalid).toBe(true);

    const presetFallbackGuidance = buildOfflineSlotDownloadGuidance({
      info,
      matchedSlotAsset: amd64Asset,
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://cdn.example.org/'],
      selectedCdnPrefix: '   ',
    });
    expect(presetFallbackGuidance.mirrorDownloadUrl).toBe(
      'https://cdn.example.org/https://github.com/cpamp-hq/cpamp/releases/download/v2.0.0-beta.3/cpamp-slot_v2.0.0-beta.3_linux_amd64.tar.gz'
    );
    expect(presetFallbackGuidance.mirrorHost).toBe('cdn.example.org');
    expect(presetFallbackGuidance.activeMirrorPrefix).toBe('https://cdn.example.org/');
    expect(presetFallbackGuidance.customPrefixInvalid).toBe(false);

    const noMirrorGuidance = buildOfflineSlotDownloadGuidance({
      info,
      matchedSlotAsset: amd64Asset,
      hostPlatform: 'linux/amd64',
      cdnPresets: ['http://insecure.example/', 'https://192.168.1.10/'],
      selectedCdnPrefix: '',
    });
    expect(noMirrorGuidance.directDownloadUrl).not.toBe('');
    expect(noMirrorGuidance.mirrorDownloadUrl).toBe('');
    expect(noMirrorGuidance.mirrorHost).toBe('');
    expect(noMirrorGuidance.activeMirrorPrefix).toBe('');
    expect(noMirrorGuidance.customPrefixInvalid).toBe(false);
  });

  it('rejects invalid release version or asset name that fails URL safety checks', () => {
    const unsafeAsset: SlotAsset = {
      ...amd64Asset,
      name: '../escape.tar.gz',
    };
    const unsafeInfo = makeReleaseInfo('v2.0.0-beta.3', [unsafeAsset]);
    const fromUnsafeName = buildOfflineSlotDownloadGuidance({
      info: unsafeInfo,
      matchedSlotAsset: unsafeAsset,
      hostPlatform: 'linux/amd64',
    });
    expect(fromUnsafeName.directDownloadUrl).toBe('');
    expect(fromUnsafeName.mirrorDownloadUrl).toBe('');

    const dotDotInfo = makeReleaseInfo('..', [amd64Asset]);
    const fromDotDotVersion = buildOfflineSlotDownloadGuidance({
      info: dotDotInfo,
      matchedSlotAsset: amd64Asset,
      hostPlatform: 'linux/amd64',
    });
    expect(fromDotDotVersion.directDownloadUrl).toBe('');
    expect(fromDotDotVersion.mirrorDownloadUrl).toBe('');
  });

  it('returns air-gapped fallback pattern and releases URL when info is null', () => {
    const arm64Fallback = buildOfflineSlotDownloadGuidance({
      info: null,
      matchedSlotAsset: null,
      hostPlatform: 'linux/arm64',
    });
    expect(arm64Fallback).toEqual({
      releasesUrl: CPAMP_RELEASES_URL,
      matchedFilename: '',
      matchedPlatform: 'linux/arm64',
      matchedSize: 0,
      directDownloadUrl: '',
      mirrorDownloadUrl: '',
      mirrorHost: '',
      activeMirrorPrefix: '',
      customPrefixInvalid: false,
      expectedPattern: 'cpamp-slot_<version>_linux_arm64.tar.gz',
    });

    const unknownHostFallback = buildOfflineSlotDownloadGuidance({
      info: null,
      hostPlatform: undefined,
    });
    expect(unknownHostFallback.matchedPlatform).toBe('');
    expect(unknownHostFallback.expectedPattern).toBe('cpamp-slot_<version>_linux_<arch>.tar.gz');
    expect(unknownHostFallback.releasesUrl).toBe(CPAMP_RELEASES_URL);
  });

  it('normalizes all 6 platforms and never falls back to a Linux slot asset on macOS/Windows', () => {
    expect(normalizeHostPlatform('linux/amd64')).toBe('linux/amd64');
    expect(normalizeHostPlatform('linux/x86_64')).toBe('linux/amd64');
    expect(normalizeHostPlatform('linux/x64')).toBe('linux/amd64');
    expect(normalizeHostPlatform('linux/arm64')).toBe('linux/arm64');
    expect(normalizeHostPlatform('linux/aarch64')).toBe('linux/arm64');
    expect(normalizeHostPlatform('darwin/amd64')).toBe('darwin/amd64');
    expect(normalizeHostPlatform('darwin/x86_64')).toBe('darwin/amd64');
    expect(normalizeHostPlatform('darwin/x64')).toBe('darwin/amd64');
    expect(normalizeHostPlatform('darwin/arm64')).toBe('darwin/arm64');
    expect(normalizeHostPlatform('darwin/aarch64')).toBe('darwin/arm64');
    expect(normalizeHostPlatform('windows/amd64')).toBe('windows/amd64');
    expect(normalizeHostPlatform('windows/x86_64')).toBe('windows/amd64');
    expect(normalizeHostPlatform('windows/x64')).toBe('windows/amd64');
    expect(normalizeHostPlatform('windows/arm64')).toBe('windows/arm64');
    expect(normalizeHostPlatform('windows/aarch64')).toBe('windows/arm64');

    const linuxAssets = [amd64Asset, arm64Asset];
    const releaseInfo = makeReleaseInfo('v2.0.0-beta.3', linuxAssets);
    for (const nonLinuxPlatform of [
      'windows/amd64',
      'windows/arm64',
      'darwin/arm64',
      'darwin/amd64',
    ]) {
      expect(findMatchedSlotAsset(linuxAssets, nonLinuxPlatform)).toBeUndefined();
      const guidance = buildOfflineSlotDownloadGuidance({
        info: releaseInfo,
        hostPlatform: nonLinuxPlatform,
      });
      expect(guidance.matchedPlatform).toBe(nonLinuxPlatform);
      expect(guidance.matchedFilename).toBe('');
      expect(guidance.directDownloadUrl).toBe('');
      expect(guidance.mirrorDownloadUrl).toBe('');
      expect(guidance.expectedPattern).toBe('');
    }
  });
});
