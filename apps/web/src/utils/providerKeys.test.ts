import { describe, expect, it } from 'vitest';
import {
  RESERVED_BUILTIN_PROVIDER_KEYS,
  canonicalizeBuiltInProviderKey,
  comparePluginIdsAscii,
  comparePluginPriority,
  isReservedBuiltInProvider,
  normalizeProviderSlug,
} from './providerKeys';

describe('providerKeys', () => {
  it('normalizes provider slugs and converts underscores to hyphens', () => {
    expect(normalizeProviderSlug('  WorkBuddy_AI  ')).toBe('workbuddy-ai');
    expect(normalizeProviderSlug('zcode_cn-01')).toBe('zcode-cn-01');
    expect(normalizeProviderSlug('')).toBe('');
    expect(normalizeProviderSlug('   ')).toBe('');
    expect(normalizeProviderSlug('../admin')).toBe('');
    expect(normalizeProviderSlug('foo/bar')).toBe('');
    expect(normalizeProviderSlug('foo.bar')).toBe('');
    expect(normalizeProviderSlug('a?b=1')).toBe('');
    expect(normalizeProviderSlug(null)).toBe('');
    expect(normalizeProviderSlug(123)).toBe('');
    expect(normalizeProviderSlug(true)).toBe('');
  });

  it('canonicalizes known built-in provider aliases while keeping kimi and kimi-ai distinct', () => {
    expect(canonicalizeBuiltInProviderKey('Anthropic')).toBe('claude');
    expect(canonicalizeBuiltInProviderKey('anti_gravity')).toBe('antigravity');
    expect(canonicalizeBuiltInProviderKey('GEMINI_CLI')).toBe('gemini');
    expect(canonicalizeBuiltInProviderKey('x_ai')).toBe('xai');
    expect(canonicalizeBuiltInProviderKey('Grok')).toBe('xai');
    expect(canonicalizeBuiltInProviderKey('Muse')).toBe('meta');
    expect(canonicalizeBuiltInProviderKey('kimi')).toBe('kimi');
    expect(canonicalizeBuiltInProviderKey('kimi_ai')).toBe('kimi-ai');
    expect(canonicalizeBuiltInProviderKey('workbuddy_cn')).toBe('workbuddy-cn');
  });

  it('treats all reserved built-in provider keys and aliases as reserved', () => {
    expect(RESERVED_BUILTIN_PROVIDER_KEYS.size).toBe(23);
    for (const reserved of [
      'codex',
      'anthropic',
      'claude',
      'antigravity',
      'anti-gravity',
      'anti_gravity',
      'gemini',
      'gemini-cli',
      'gemini_cli',
      'aistudio',
      'vertex',
      'qwen',
      'iflow',
      'kimi',
      'kimi-ai',
      'kimi_ai',
      'xai',
      'x-ai',
      'x_ai',
      'grok',
      'devin',
      'meta',
      'muse',
      'siwc',
      'openai',
      'openai-compatibility',
      'openai_compatibility',
      'unknown',
    ]) {
      expect(isReservedBuiltInProvider(reserved), reserved).toBe(true);
    }

    expect(isReservedBuiltInProvider('workbuddy')).toBe(false);
    expect(isReservedBuiltInProvider('workbuddy_ai')).toBe(false);
    expect(isReservedBuiltInProvider('')).toBe(false);
    expect(isReservedBuiltInProvider('../codex')).toBe(false);
  });

  it('orders plugin IDs by deterministic ASCII code points matching Go CPA', () => {
    expect(comparePluginIdsAscii('Z-plugin', 'a-plugin')).toBe(-1);
    expect(comparePluginIdsAscii('a-plugin', 'Z-plugin')).toBe(1);
    expect(comparePluginIdsAscii('a-b', 'a_b')).toBe(-1);
    expect(comparePluginIdsAscii('same', 'same')).toBe(0);

    const ids = ['a-plugin', 'Z-plugin', 'a_b', 'a-b', '0-plugin'];
    expect([...ids].sort(comparePluginIdsAscii)).toEqual([
      '0-plugin',
      'Z-plugin',
      'a-b',
      'a-plugin',
      'a_b',
    ]);
  });

  it('sorts plugins by higher finite priority first and breaks ties with ASCII code-point order', () => {
    const candidates = [
      { id: 'a-plugin', priority: 10 },
      { id: 'Z-plugin', priority: 10 },
      { id: 'a_b', priority: 10 },
      { id: 'a-b', priority: 10 },
      { id: 'high', priority: 25 },
      { id: 'default-undefined' },
      { id: 'default-nonfinite', priority: Number.POSITIVE_INFINITY },
      { id: 'negative', priority: -5 },
    ];

    expect([...candidates].sort(comparePluginPriority).map((item) => item.id)).toEqual([
      'high',
      'Z-plugin',
      'a-b',
      'a-plugin',
      'a_b',
      'default-nonfinite',
      'default-undefined',
      'negative',
    ]);
  });
});
