import { describe, expect, it } from 'vitest';

import {
  ANTIGRAVITY_HUB_PLATFORM,
  ANTIGRAVITY_HUB_VERSION,
  ANTIGRAVITY_REQUEST_HEADERS,
  ANTIGRAVITY_USER_AGENT,
  buildAntigravityUserAgent,
  CLAUDE_REQUEST_HEADERS,
  CLAUDE_RESET_REQUEST_HEADERS,
  CLAUDE_RESET_STATUS_URL,
  CLAUDE_USAGE_URL,
  LEGACY_DEFAULT_XAI_INFERENCE_USER_AGENTS,
  XAI_GROK_CLIENT_VERSION,
  XAI_GROK_USER_AGENT,
  XAI_INFERENCE_USER_AGENT,
  XAI_REQUEST_HEADERS,
  isLegacyDefaultXaiInferenceUserAgent,
  normalizeXaiInferenceUserAgent,
} from './constants';

const versionAtLeast = (version: string, floor: string): boolean => {
  const actual = version.split('.').map((part) => Number.parseInt(part, 10) || 0);
  const required = floor.split('.').map((part) => Number.parseInt(part, 10) || 0);
  const length = Math.max(actual.length, required.length);

  for (let index = 0; index < length; index += 1) {
    const actualPart = actual[index] ?? 0;
    const requiredPart = required[index] ?? 0;
    if (actualPart !== requiredPart) return actualPart > requiredPart;
  }

  return true;
};

describe('Antigravity client identity', () => {
  it('meets the CPA Antigravity Hub compatibility floor', () => {
    expect(versionAtLeast(ANTIGRAVITY_HUB_VERSION, '2.23.0')).toBe(true);
  });

  it('keeps the Hub user agent and request header synchronized', () => {
    expect(ANTIGRAVITY_USER_AGENT).toBe(
      `antigravity/hub/${ANTIGRAVITY_HUB_VERSION} ${ANTIGRAVITY_HUB_PLATFORM}`
    );
    expect(buildAntigravityUserAgent({ version: '2.24.1', platform: 'darwin/arm64' })).toBe(
      'antigravity/hub/2.24.1 darwin/arm64'
    );
    expect(ANTIGRAVITY_REQUEST_HEADERS['User-Agent']).toBe(ANTIGRAVITY_USER_AGENT);
  });
});

describe('xAI Grok client identity', () => {
  it('uses Grok CLI 1.0.46 above the minimum supported client version floor', () => {
    expect(XAI_GROK_CLIENT_VERSION).toBe('1.0.46');
    expect(versionAtLeast(XAI_GROK_CLIENT_VERSION, '1.0.13')).toBe(true);
  });

  it('keeps Grok user agents and request headers synchronized with the client version', () => {
    expect(XAI_GROK_USER_AGENT).toBe('grok-pager/1.0.46 grok-shell/1.0.46 (macos; aarch64)');
    expect(XAI_INFERENCE_USER_AGENT).toBe('xai-grok-workspace/1.0.46');
    expect(XAI_REQUEST_HEADERS['x-grok-client-version']).toBe('1.0.46');
    expect(XAI_REQUEST_HEADERS['user-agent']).toBe(XAI_GROK_USER_AGENT);
  });

  it('upgrades exact legacy built-in inference user agents idempotently while preserving custom ones', () => {
    expect(LEGACY_DEFAULT_XAI_INFERENCE_USER_AGENTS).toEqual([
      'xai-grok-workspace/0.2.101',
      'xai-grok-workspace/1.0.44',
    ]);
    expect(isLegacyDefaultXaiInferenceUserAgent('xai-grok-workspace/0.2.101')).toBe(true);
    expect(isLegacyDefaultXaiInferenceUserAgent('  xai-grok-workspace/1.0.44  ')).toBe(true);
    expect(isLegacyDefaultXaiInferenceUserAgent('xai-grok-workspace/0.2.101-custom')).toBe(false);
    expect(isLegacyDefaultXaiInferenceUserAgent('xai-grok-workspace/0.2.93')).toBe(false);

    expect(normalizeXaiInferenceUserAgent('xai-grok-workspace/0.2.101')).toBe(
      'xai-grok-workspace/1.0.46'
    );
    expect(normalizeXaiInferenceUserAgent('  xai-grok-workspace/1.0.44  ')).toBe(
      'xai-grok-workspace/1.0.46'
    );
    expect(normalizeXaiInferenceUserAgent('')).toBe('xai-grok-workspace/1.0.46');
    expect(normalizeXaiInferenceUserAgent(undefined, 'xai-grok-workspace/0.2.101')).toBe(
      'xai-grok-workspace/1.0.46'
    );
    expect(normalizeXaiInferenceUserAgent('', '  custom-fallback/2.0  ')).toBe(
      'custom-fallback/2.0'
    );

    for (const custom of [
      'my-custom-agent/1.0',
      'xai-grok-workspace/0.2.101-custom',
      'xai-grok-workspace/0.2.93',
      'XAI-GROK-WORKSPACE/0.2.101',
    ]) {
      const normalized = normalizeXaiInferenceUserAgent(`  ${custom}  `);
      expect(normalized).toBe(custom);
      expect(normalizeXaiInferenceUserAgent(normalized)).toBe(custom);
    }

    expect(
      normalizeXaiInferenceUserAgent(normalizeXaiInferenceUserAgent('xai-grok-workspace/0.2.101'))
    ).toBe('xai-grok-workspace/1.0.46');
  });
});

describe('Claude quota endpoints', () => {
  it('keeps the regular usage refresh on the plain usage URL and headers', () => {
    expect(CLAUDE_USAGE_URL).toBe('https://api.anthropic.com/api/oauth/usage');
    expect(CLAUDE_REQUEST_HEADERS).toEqual({
      Authorization: 'Bearer $TOKEN$',
      'Content-Type': 'application/json',
      'anthropic-beta': 'oauth-2025-04-20',
    });
  });

  it('reads the opt-in reset program through a separate URL and header set', () => {
    expect(CLAUDE_RESET_STATUS_URL).toBe(
      'https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1'
    );
    expect(CLAUDE_RESET_REQUEST_HEADERS).toEqual({
      ...CLAUDE_REQUEST_HEADERS,
      'User-Agent': 'claude-cli/2.1.280 (external, cli)',
    });
  });
});
