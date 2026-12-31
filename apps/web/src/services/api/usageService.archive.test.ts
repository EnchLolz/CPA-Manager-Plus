import axios, { AxiosError, AxiosHeaders } from 'axios';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { getUsageServiceErrorCode, usageServiceApi } from './usageService';

describe('usageService archive and structured error extraction', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it.each(['archiving', 'verifying', 'deleting'] as const)(
    'resumes an archive with %s in the query and no request body',
    async (stage) => {
      const signal = new AbortController().signal;
      const post = vi.spyOn(axios, 'post').mockResolvedValueOnce({ data: {} });

      await usageServiceApi.resumeArchive(
        'http://manager.local:18317',
        'admin-key',
        'archive/id',
        false,
        signal,
        stage
      );

      expect(post).toHaveBeenCalledTimes(1);
      expect(post).toHaveBeenCalledWith(
        'http://manager.local:18317/v0/management/usage/archives/archive%2Fid/resume',
        undefined,
        expect.objectContaining({
          params: { wait: false, expected_stage: stage },
          signal,
        })
      );
    }
  );

  it('omits expected_stage when no stage is supplied and preserves the default wait', async () => {
    const post = vi.spyOn(axios, 'post').mockResolvedValueOnce({ data: {} });

    await usageServiceApi.resumeArchive('http://manager.local:18317', 'admin-key', 'archive-id');

    expect(post).toHaveBeenCalledTimes(1);
    expect(post).toHaveBeenCalledWith(
      'http://manager.local:18317/v0/management/usage/archives/archive-id/resume',
      undefined,
      expect.objectContaining({ params: { wait: true } })
    );
  });

  it('extracts model_price_structure_locked_by_usage_archive across direct, wrapped, and stringified 409 payloads', async () => {
    const lockedCode = 'model_price_structure_locked_by_usage_archive';
    const axios409 = new AxiosError(
      'Request failed with status code 409',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      {
        data: { error: 'structure locked', code: lockedCode },
        status: 409,
        statusText: 'Conflict',
        headers: {},
        config: { headers: new AxiosHeaders() },
      }
    );

    expect(getUsageServiceErrorCode(axios409)).toBe(lockedCode);
    expect(getUsageServiceErrorCode({ response: { status: 409, data: { code: lockedCode } } })).toBe(
      lockedCode
    );
    expect(
      getUsageServiceErrorCode({
        response: { status: 409, data: JSON.stringify({ code: lockedCode, error: 'locked' }) },
      })
    ).toBe(lockedCode);
    expect(getUsageServiceErrorCode(JSON.stringify({ code: lockedCode }))).toBe(lockedCode);
    expect(
      getUsageServiceErrorCode(
        Object.assign(new Error('wrapped'), {
          cause: Object.assign(new Error('structure locked'), { code: lockedCode, status: 409 }),
        })
      )
    ).toBe(lockedCode);
    const post = vi.spyOn(axios, 'post');
    post.mockRejectedValueOnce(axios409);
    await expect(
      usageServiceApi.syncModelPrices('http://manager.local:18317', 'admin-key', ['gpt-5'])
    ).rejects.toMatchObject({
      name: 'UsageServiceApiError',
      status: 409,
      code: lockedCode,
    });

    const stringifiedAxios409 = new AxiosError(
      'Request failed with status code 409',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      {
        data: JSON.stringify({ error: 'structure locked from raw json', code: lockedCode }),
        status: 409,
        statusText: 'Conflict',
        headers: {},
        config: { headers: new AxiosHeaders() },
      }
    );
    post.mockRejectedValueOnce(stringifiedAxios409);
    await expect(
      usageServiceApi.syncModelPrices('http://manager.local:18317', 'admin-key', ['gpt-5'])
    ).rejects.toMatchObject({
      name: 'UsageServiceApiError',
      status: 409,
      code: lockedCode,
      message: 'structure locked from raw json',
    });
  });

  it('does not misclassify CPA ApiError HTTP 401/405/412 while preserving UsageServiceApiError and Fresh HTTP 428 fallbacks', () => {
    const cpaUnauthorizedError = Object.assign(new Error('invalid management key'), {
      name: 'ApiError',
      status: 401,
      code: 'ERR_BAD_REQUEST',
      data: { error: 'invalid management key' },
    });
    expect(getUsageServiceErrorCode(cpaUnauthorizedError)).toBe('');

    const cpaMethodNotAllowedError = Object.assign(new Error('method not allowed'), {
      name: 'ApiError',
      status: 405,
    });
    expect(getUsageServiceErrorCode(cpaMethodNotAllowedError)).toBe('');

    const cpaPreconditionFailedError = Object.assign(new Error('ETag mismatch'), {
      name: 'ApiError',
      status: 412,
    });
    expect(getUsageServiceErrorCode(cpaPreconditionFailedError)).toBe('');

    const usageServiceUnauthorizedError = Object.assign(new Error('unauthorized'), {
      name: 'UsageServiceApiError',
      status: 401,
    });
    expect(getUsageServiceErrorCode(usageServiceUnauthorizedError)).toBe('invalid_admin_key');

    const usageServicePreconditionError = Object.assign(new Error('not configured'), {
      name: 'UsageServiceApiError',
      status: 412,
    });
    expect(getUsageServiceErrorCode(usageServicePreconditionError)).toBe(
      'usage_service_not_configured'
    );

    const apiErrorWithUsageServicePayload = Object.assign(new Error('invalid admin key'), {
      name: 'ApiError',
      status: 401,
      code: 'ERR_BAD_REQUEST',
      data: { code: 'invalid_admin_key' },
    });
    expect(getUsageServiceErrorCode(apiErrorWithUsageServicePayload)).toBe('invalid_admin_key');

    const freshPreconditionRequiredApiError = Object.assign(
      new Error('usage service is not configured'),
      {
        name: 'ApiError',
        status: 428,
      }
    );
    expect(getUsageServiceErrorCode(freshPreconditionRequiredApiError)).toBe(
      'usage_service_not_configured'
    );

    const barePreconditionRequiredError = Object.assign(
      new Error('usage service is not configured'),
      { status: 428 }
    );
    expect(getUsageServiceErrorCode(barePreconditionRequiredError)).toBe(
      'usage_service_not_configured'
    );
  });
});
