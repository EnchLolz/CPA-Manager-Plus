import { describe, expect, it } from 'vitest';
import {
  AntigravityValidationError,
  extractAntigravityActionLinkFromText,
  formatAntigravityErrorForDisplay,
  getAntigravityValidationError,
  googleAccountsUrl,
  parseTrustedAntigravityActionUrl,
  stripTrustedAntigravityActionUrls,
  resolveAntigravityActionLink,
} from './antigravityErrorLinks';

const VALIDATION_URL = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';
const APPEAL_FORM_URL = 'https://forms.gle/exampleAppeal123';

describe('parseTrustedAntigravityActionUrl', () => {
  it('accepts https accounts.google.com URLs and rejects unsafe or spoofed URLs', () => {
    expect(googleAccountsUrl(VALIDATION_URL)).toBe(VALIDATION_URL);
    expect(googleAccountsUrl('http://accounts.google.com/signin')).toBeUndefined();
    expect(googleAccountsUrl('javascript:alert(1)')).toBeUndefined();
    expect(googleAccountsUrl('https://accounts.google.com.evil.example/signin')).toBeUndefined();
    expect(googleAccountsUrl('https://user:pass@accounts.google.com/signin')).toBeUndefined();
    expect(googleAccountsUrl('https://accounts.google.com:8443/signin')).toBeUndefined();
    expect(googleAccountsUrl('https://accounts.google.com/signin?token=[redacted]')).toBeUndefined();
    expect(googleAccountsUrl('https://accounts.google.com/signin?plt=abc...')).toBeUndefined();
  });

  it('allows trusted Google appeal hosts only for appeal kind', () => {
    expect(parseTrustedAntigravityActionUrl(APPEAL_FORM_URL, 'validation')).toBeUndefined();
    expect(parseTrustedAntigravityActionUrl(APPEAL_FORM_URL, 'appeal')).toBe(APPEAL_FORM_URL);
    expect(
      parseTrustedAntigravityActionUrl('https://docs.google.com/forms/d/e/123/viewform', 'appeal')
    ).toBe('https://docs.google.com/forms/d/e/123/viewform');
    expect(
      parseTrustedAntigravityActionUrl('https://docs.google.com/document/d/123/edit', 'appeal')
    ).toBeUndefined();
    expect(
      parseTrustedAntigravityActionUrl('https://support.google.com/accounts/answer/40695', 'appeal')
    ).toBe('https://support.google.com/accounts/answer/40695');
    expect(
      parseTrustedAntigravityActionUrl(
        'https://docs.google.com/forms/../document/d/123/edit',
        'appeal'
      )
    ).toBeUndefined();
    expect(googleAccountsUrl('https://accounts.google.com/signin?plt=abc\u2026')).toBeUndefined();
  });
});

describe('getAntigravityValidationError', () => {
  it('extracts VALIDATION_REQUIRED with validation_url from 403 responses', () => {
    const error = getAntigravityValidationError(
      {
        hasStatusCode: true,
        statusCode: 403,
        header: {},
        bodyText: '',
        body: {
          error: {
            code: 403,
            message: 'Verify your account to continue.',
            details: [
              {
                '@type': 'type.googleapis.com/google.rpc.ErrorInfo',
                reason: 'VALIDATION_REQUIRED',
                metadata: {
                  validation_url: VALIDATION_URL,
                },
              },
            ],
          },
        },
      },
      'Fallback verify message'
    );

    expect(error).toBeInstanceOf(AntigravityValidationError);
    expect(error?.status).toBe(403);
    expect(error?.message).toBe('Verify your account to continue.');
    expect(error?.url).toBe(VALIDATION_URL);
    expect(error?.actionKind).toBe('validation');
  });

  it('drops untrusted validation_url while preserving VALIDATION_REQUIRED', () => {
    const error = getAntigravityValidationError(
      {
        hasStatusCode: true,
        statusCode: 403,
        header: {},
        bodyText: '',
        body: {
          error: {
            details: [
              {
                reason: 'VALIDATION_REQUIRED',
                metadata: {
                  validationUrl: 'https://accounts.google.com.example.org/verify',
                },
              },
            ],
          },
        },
      },
      'Fallback verify message'
    );

    expect(error).toBeInstanceOf(AntigravityValidationError);
    expect(error?.message).toBe('Fallback verify message');
    expect(error?.url).toBeUndefined();
  });

  it('extracts TOS_VIOLATION appeal_url and ignores non-403 statuses', () => {
    const appealError = getAntigravityValidationError(
      {
        hasStatusCode: true,
        statusCode: 403,
        header: {},
        bodyText: '',
        body: {
          error: {
            message: 'Account disabled for TOS violation.',
            details: [
              {
                reason: 'TOS_VIOLATION',
                metadata: { appeal_url: APPEAL_FORM_URL },
              },
            ],
          },
        },
      },
      'Fallback'
    );
    expect(appealError?.url).toBe(APPEAL_FORM_URL);
    expect(appealError?.actionKind).toBe('appeal');

    expect(
      getAntigravityValidationError(
        {
          hasStatusCode: true,
          statusCode: 400,
          header: {},
          bodyText: '',
          body: {
            error: {
              details: [{ reason: 'VALIDATION_REQUIRED', metadata: { validation_url: VALIDATION_URL } }],
            },
          },
        },
        'Fallback'
      )
    ).toBeUndefined();
  });
});

describe('extractAntigravityActionLinkFromText', () => {
  it('extracts validation_url from full JSON with unicode-escaped ampersands', () => {
    const payload =
      '{"error":{"code":403,"message":"Verify your account to continue.","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u0026plt=abc123"}}]}}';

    expect(extractAntigravityActionLinkFromText(payload, { provider: 'antigravity' })).toEqual({
      url: VALIDATION_URL,
      kind: 'validation',
    });
  });

  it('extracts complete validation_url from truncated JSON but rejects truncated or redacted URLs', () => {
    const truncatedAfterUrl =
      '{"error":{"code":403,"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123","extra":"long...';
    expect(
      extractAntigravityActionLinkFromText(truncatedAfterUrl, { provider: 'antigravity' })
    ).toEqual({
      url: VALIDATION_URL,
      kind: 'validation',
    });

    const truncatedMidUrl =
      '{"error":{"code":403,"details":[{"metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1&plt=abc...';
    expect(
      extractAntigravityActionLinkFromText(truncatedMidUrl, { provider: 'antigravity' })
    ).toBeNull();

    const redactedUrl =
      '{"error":{"details":[{"metadata":{"validation_url":"https://accounts.google.com/signin/continue?session=[redacted]"}}]}}';
    expect(extractAntigravityActionLinkFromText(redactedUrl)).toBeNull();
  });

  it('extracts inline trusted URLs and trims trailing punctuation while scoping appeal hosts', () => {
    expect(
      extractAntigravityActionLinkFromText(
        `Please verify your account (${VALIDATION_URL}).`,
        { provider: 'antigravity' }
      )
    ).toEqual({
      url: VALIDATION_URL,
      kind: 'validation',
    });

    expect(
      extractAntigravityActionLinkFromText(`See docs at ${APPEAL_FORM_URL}`, {
        provider: 'codex',
      })
    ).toBeNull();

    expect(
      extractAntigravityActionLinkFromText(
        '{"error":{"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com.evil.example/verify"}}]}}',
        { provider: 'antigravity' }
      )
    ).toBeNull();

    expect(
      extractAntigravityActionLinkFromText(`TOS_VIOLATION appeal: ${APPEAL_FORM_URL}`, {
        provider: 'antigravity',
      })
    ).toEqual({
      url: APPEAL_FORM_URL,
      kind: 'appeal',
    });
  });

  it('rejects \\u0026-escaped truncated/redacted structured URLs and escaped control chars without prefix salvage', () => {
    const truncatedUnicodeAmp =
      '{"error":{"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u0026plt=abc...';
    expect(
      extractAntigravityActionLinkFromText(truncatedUnicodeAmp, { provider: 'antigravity' })
    ).toBeNull();

    const redactedAfterUnicodeAmp =
      '{"error":{"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1\\u0026token=[redacted]"}}]}}';
    expect(
      extractAntigravityActionLinkFromText(redactedAfterUnicodeAmp, { provider: 'antigravity' })
    ).toBeNull();

    const escapedNewlineInTruncated =
      '{"error":{"details":[{"metadata":{"validation_url":"https://accounts.google.com/signin\\ncontinue","extra":"truncated';
    expect(
      extractAntigravityActionLinkFromText(escapedNewlineInTruncated, { provider: 'antigravity' })
    ).toBeNull();

    const escapedAccessTokenInJson =
      '{"error":{"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?sarp=1\\u0026access_token=super-secret-value"}}]}}';
    expect(
      extractAntigravityActionLinkFromText(escapedAccessTokenInJson, { provider: 'antigravity' })
    ).toBeNull();

    const messageWithUnicodeAmp =
      '{"error":{"message":"Verify your account at https://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u0026plt=abc123"}}';
    expect(
      extractAntigravityActionLinkFromText(messageWithUnicodeAmp, { provider: 'antigravity' })
    ).toEqual({
      url: VALIDATION_URL,
      kind: 'validation',
    });
  });

  it('extracts complete URLs followed by escaped prose delimiters like \\u003e and \\u2028 in truncated JSON messages while rejecting incomplete escapes', () => {
    const truncatedGoAngleMessage =
      '{"error":{"message":"Verify your account at \\u003chttps://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u003e, retry';
    expect(
      extractAntigravityActionLinkFromText(truncatedGoAngleMessage, { provider: 'antigravity' })
    ).toEqual({
      url: 'https://accounts.google.com/signin/continue?sarp=1&scc=1',
      kind: 'validation',
    });

    const truncatedLineSepMessage =
      '{"error":{"message":"Verify your account at https://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u2028Please retry';
    expect(
      extractAntigravityActionLinkFromText(truncatedLineSepMessage, { provider: 'antigravity' })
    ).toEqual({
      url: 'https://accounts.google.com/signin/continue?sarp=1&scc=1',
      kind: 'validation',
    });

    const truncatedIncompleteEscape =
      '{"error":{"message":"Verify your account at https://accounts.google.com/signin/continue?sarp=1\\u002';
    expect(
      extractAntigravityActionLinkFromText(truncatedIncompleteEscape, { provider: 'antigravity' })
    ).toBeNull();

    const truncatedUppercaseHexDelimiter =
      '{"error":{"message":"Verify your account at \\u003chttps://accounts.google.com/signin/continue?sarp=1\\u0026scc=1\\u003E, retry';
    expect(
      extractAntigravityActionLinkFromText(truncatedUppercaseHexDelimiter, {
        provider: 'antigravity',
      })
    ).toEqual({
      url: 'https://accounts.google.com/signin/continue?sarp=1&scc=1',
      kind: 'validation',
    });

    const truncatedMalformedUppercaseU =
      '{"error":{"message":"Verify your account at https://accounts.google.com/signin/continue?sarp=1\\U003E, retry';
    expect(
      extractAntigravityActionLinkFromText(truncatedMalformedUppercaseU, {
        provider: 'antigravity',
      })
    ).toBeNull();

    const truncatedPlainTextEscapedNewline =
      '{"error":{"message":"Verify your account at https://accounts.google.com/signin\\ncontinue';
    expect(
      extractAntigravityActionLinkFromText(truncatedPlainTextEscapedNewline, {
        provider: 'antigravity',
      })
    ).toBeNull();
  });

  it('rejects non-Antigravity providers, non-appeal support links, and uncontextualized URLs', () => {
    expect(
      extractAntigravityActionLinkFromText(
        `{"error":{"details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"${VALIDATION_URL}"}}]}}`,
        { provider: 'codex' }
      )
    ).toBeNull();

    expect(
      extractAntigravityActionLinkFromText(
        'Quota exceeded. See https://support.google.com/cloud/answer/12345 for limits.',
        { provider: 'antigravity' }
      )
    ).toBeNull();

    expect(
      extractAntigravityActionLinkFromText('Visit https://accounts.google.com/about for info.', {
        provider: 'antigravity',
      })
    ).toBeNull();
  });
});

describe('resolveAntigravityActionLink', () => {
  it('prefers explicit validation url over tosAppealUrl and text fallbacks', () => {
    expect(
      resolveAntigravityActionLink({
        validation: { url: VALIDATION_URL, kind: 'validation' },
        tosAppealUrl: APPEAL_FORM_URL,
        statusMessage: 'Verify at https://accounts.google.com/other',
        provider: 'antigravity',
      })
    ).toEqual({
      url: VALIDATION_URL,
      kind: 'validation',
    });

    expect(
      resolveAntigravityActionLink({
        tosAppealUrl: APPEAL_FORM_URL,
        provider: 'antigravity',
      })
    ).toEqual({
      url: APPEAL_FORM_URL,
      kind: 'appeal',
    });
  });

  it('enforces antigravity provider scope on explicit fields and strips trusted URLs for persistence', () => {
    expect(
      resolveAntigravityActionLink({
        validation: { url: VALIDATION_URL, kind: 'validation' },
        tosAppealUrl: APPEAL_FORM_URL,
        provider: 'codex',
      })
    ).toBeNull();

    const stripped = stripTrustedAntigravityActionUrls(
      `Verify your account to continue: ${VALIDATION_URL}`
    );
    expect(stripped).toBe('Verify your account to continue');
    expect(extractAntigravityActionLinkFromText(stripped, { provider: 'antigravity' })).toBeNull();

    const rejectedSensitiveUrl =
      'https://accounts.google.com/signin/continue?sarp=1&access_token=super-secret-value';
    const strippedRejected = stripTrustedAntigravityActionUrls(
      `Verify your account to continue: ${rejectedSensitiveUrl}`
    );
    expect(strippedRejected).toBe('Verify your account to continue');
    expect(strippedRejected).not.toContain('accounts.google.com');
    expect(strippedRejected).not.toContain('super-secret-value');

    const strippedEscapedRejected = stripTrustedAntigravityActionUrls(
      '{"validation_url":"https:\\/\\/accounts.google.com\\/signin\\/continue?sarp=1\\u0026access_token=super-secret-value"}'
    );
    expect(strippedEscapedRejected).toBe('{"validation_url":""}');

    const strippedUnicodeEscapedRejected = stripTrustedAntigravityActionUrls(
      '{"validation_url":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue?sarp=1\\u0026access_token=super-secret-value"}'
    );
    expect(strippedUnicodeEscapedRejected).toBe('{"validation_url":""}');
    expect(strippedUnicodeEscapedRejected).not.toContain('accounts.google.com');
    expect(strippedUnicodeEscapedRejected).not.toContain('super-secret-value');

    const strippedEscapedNewlineField = stripTrustedAntigravityActionUrls(
      '{"validation_url":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue\\n?sarp=1&access_token=super-secret-value"}'
    );
    expect(strippedEscapedNewlineField).toBe('{"validation_url":""}');
    expect(strippedEscapedNewlineField).not.toContain('accounts.google.com');
    expect(strippedEscapedNewlineField).not.toContain('super-secret-value');

    const strippedEscapedKeyField = stripTrustedAntigravityActionUrls(
      '{"validation\\u005furl":"https\\u003a\\u002f\\u002faccounts.google.com\\u002fsignin\\u002fcontinue\\n?sarp=1&access_token=super-secret-value"}'
    );
    expect(strippedEscapedKeyField).toBe('{"validation\\u005furl":""}');
    expect(strippedEscapedKeyField).not.toContain('accounts.google.com');
    expect(strippedEscapedKeyField).not.toContain('super-secret-value');

    const strippedTruncatedJsonField = stripTrustedAntigravityActionUrls(
      '{"validation\\u005furl":"https://accounts.google.com/signin/continue?sarp=1&access_token=super-secret'
    );
    expect(strippedTruncatedJsonField).toBe('{"validation\\u005furl":""');
    expect(strippedTruncatedJsonField).not.toContain('accounts.google.com');
    expect(strippedTruncatedJsonField).not.toContain('super-secret');

    const strippedUrlFirstHint = stripTrustedAntigravityActionUrls(
      '{"hint":"https://accounts.google.com/signin/continue?sarp=1 Verify your account before retrying"}'
    );
    expect(strippedUrlFirstHint).not.toContain('accounts.google.com');
    expect(strippedUrlFirstHint).toContain('Verify your account before retrying');
    const parsedHint: unknown = JSON.parse(strippedUrlFirstHint);
    expect(parsedHint).toEqual({ hint: expect.stringContaining('Verify your account before retrying') });

    const strippedEscapedSpaceHint = stripTrustedAntigravityActionUrls(
      '{"hint":"https://accounts.google.com/signin/continue?sarp=1\\u0020Verify your account before retrying"}'
    );
    expect(strippedEscapedSpaceHint).not.toContain('accounts.google.com');
    const parsedEscapedSpaceHint: unknown = JSON.parse(strippedEscapedSpaceHint);
    expect(parsedEscapedSpaceHint).toEqual({
      hint: ' Verify your account before retrying',
    });

    const strippedUnicodeSpaceHint = stripTrustedAntigravityActionUrls(
      '{"hint":"https://accounts.google.com/signin/continue?sarp=1\\u3000Verify your account before retrying"}'
    );
    expect(strippedUnicodeSpaceHint).not.toContain('accounts.google.com');
    const parsedUnicodeSpaceHint: unknown = JSON.parse(strippedUnicodeSpaceHint);
    expect(parsedUnicodeSpaceHint).toEqual({
      hint: '\u3000Verify your account before retrying',
    });

    const strippedTwoLinksUnicodeSpace = stripTrustedAntigravityActionUrls(
      '{"hint":"https://accounts.google.com/signin/continue?sarp=1\\u3000https://forms.gle/appeal123\\u3000Verify your account before retrying"}'
    );
    expect(strippedTwoLinksUnicodeSpace).not.toContain('accounts.google.com');
    expect(strippedTwoLinksUnicodeSpace).not.toContain('forms.gle');
    expect(JSON.parse(strippedTwoLinksUnicodeSpace)).toEqual({
      hint: '\u3000\u3000Verify your account before retrying',
    });

    const strippedMixedLinksUnicodeSpace = stripTrustedAntigravityActionUrls(
      '{"hint":"https://example.com/help\\u3000https://accounts.google.com/signin/continue?sarp=1&access_token=secret\\u2028Verify your account"}'
    );
    expect(strippedMixedLinksUnicodeSpace).toContain('https://example.com/help');
    expect(strippedMixedLinksUnicodeSpace).not.toContain('accounts.google.com');
    expect(strippedMixedLinksUnicodeSpace).not.toContain('secret');
    expect(JSON.parse(strippedMixedLinksUnicodeSpace)).toEqual({
      hint: 'https://example.com/help\u3000\u2028Verify your account',
    });

    const strippedGoEscapedAngles = stripTrustedAntigravityActionUrls(
      '{"hint":"详情见\\u003chttps://example.com/docs\\u003e，请验证\\u003chttps://accounts.google.com/signin/continue?sarp=1\\u0026access_token=secret\\u003e完成验证"}'
    );
    expect(strippedGoEscapedAngles).toContain('https://example.com/docs');
    expect(strippedGoEscapedAngles).not.toContain('accounts.google.com');
    expect(strippedGoEscapedAngles).not.toContain('secret');
    expect(JSON.parse(strippedGoEscapedAngles)).toEqual({
      hint: '详情见<https://example.com/docs>，请验证<>完成验证',
    });

    const nonAntigravityPreserved = 'Keep (https://example.com/status)  unchanged: ';
    expect(stripTrustedAntigravityActionUrls(nonAntigravityPreserved)).toBe(
      nonAntigravityPreserved
    );

    const strippedParenthetical = stripTrustedAntigravityActionUrls(
      `Verify your account (${VALIDATION_URL}).`
    );
    expect(strippedParenthetical).toBe('Verify your account.');
  });

  it('extracts nested error.tos_appeal_url and formats readable error text cleanly', () => {
    const jsonPayload = JSON.stringify({
      error: {
        code: 403,
        message: 'TOS_VIOLATION: Account restricted',
        tos_appeal_url: APPEAL_FORM_URL,
      },
    });
    expect(extractAntigravityActionLinkFromText(jsonPayload, { provider: 'antigravity' })).toEqual({
      url: APPEAL_FORM_URL,
      kind: 'appeal',
    });
    expect(formatAntigravityErrorForDisplay(jsonPayload, true)).toBe(
      'TOS_VIOLATION: Account restricted'
    );
    expect(
      formatAntigravityErrorForDisplay(
        `认证 · TOS_VIOLATION: Account restricted, submit appeal at ${APPEAL_FORM_URL}`,
        true
      )
    ).toBe('认证 · TOS_VIOLATION: Account restricted');
    expect(
      formatAntigravityErrorForDisplay(
        `TOS_VIOLATION: Account restricted, submit appeal at ${APPEAL_FORM_URL}`,
        false
      )
    ).toContain(APPEAL_FORM_URL);
  });
});
