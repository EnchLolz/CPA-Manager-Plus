import { describe, expect, it } from 'vitest';
import { attachDiscoveryCompleteness } from '@/services/api/models';
import type { ModelInfo } from '@/utils/models';
import type { ModelEntry } from './types';
import {
  canDetectMissingModels,
  findMissingConfiguredModels,
  removeConfiguredModelsByIndexes,
} from './modelDiscoveryDiff';

const upstreamModels: ModelInfo[] = [
  { name: 'gpt-4.1', alias: 'gpt41' },
  { name: 'gpt-4o-mini' },
];

describe('modelDiscoveryDiff', () => {
  it('allows missing-model detection only when upstream /models loaded successfully, non-empty, not truncated, and single-credential', () => {
    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: false,
        error: '',
        discoveredModels: upstreamModels,
      })
    ).toBe(true);

    expect(
      canDetectMissingModels({
        modelsLoaded: false,
        fetching: false,
        error: '',
        discoveredModels: upstreamModels,
      })
    ).toBe(false);

    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: true,
        error: '',
        discoveredModels: upstreamModels,
      })
    ).toBe(false);

    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: false,
        error: '502 Bad Gateway',
        discoveredModels: upstreamModels,
      })
    ).toBe(false);

    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: false,
        error: '',
        discoveredModels: [],
      })
    ).toBe(false);

    // P1-01: partial/truncated pagination must block missing-model removal
    const partialList = attachDiscoveryCompleteness([...upstreamModels], 'partial');
    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: false,
        error: '',
        discoveredModels: partialList,
      })
    ).toBe(false);

    // P1-02: multi-credential OpenAI providers must block single-key global cleanup
    expect(
      canDetectMissingModels({
        modelsLoaded: true,
        fetching: false,
        error: '',
        discoveredModels: upstreamModels,
        multiCredentialBlocked: true,
      })
    ).toBe(false);
  });

  it('preserves entry-level granularity for duplicate model names with distinct aliases', () => {
    const configured: ModelEntry[] = [
      { name: 'GPT-4.1', alias: 'main-gpt' },
      { name: 'gpt-3.5-turbo', alias: 'production' },
      { name: 'gpt-3.5-turbo', alias: 'development' },
      { name: 'o1-preview', alias: '' },
      { name: '   ', alias: '' },
    ];

    const missing = findMissingConfiguredModels({
      modelEntries: configured,
      discoveredModels: upstreamModels,
      modelsLoaded: true,
      fetching: false,
      error: '',
    });

    expect(missing).toEqual([
      {
        id: 'entry:1',
        entryIndex: 1,
        key: 'gpt-3.5-turbo',
        name: 'gpt-3.5-turbo',
        alias: 'production',
      },
      {
        id: 'entry:2',
        entryIndex: 2,
        key: 'gpt-3.5-turbo',
        name: 'gpt-3.5-turbo',
        alias: 'development',
      },
      {
        id: 'entry:3',
        entryIndex: 3,
        key: 'o1-preview',
        name: 'o1-preview',
        alias: '',
      },
    ]);
  });

  it('returns no missing models when upstream fetch failed, returned empty, was partial, or multi-credential blocked', () => {
    const configured: ModelEntry[] = [{ name: 'gpt-3.5-turbo', alias: 'legacy' }];

    expect(
      findMissingConfiguredModels({
        modelEntries: configured,
        discoveredModels: [],
        modelsLoaded: true,
        fetching: false,
        error: '',
      })
    ).toEqual([]);

    expect(
      findMissingConfiguredModels({
        modelEntries: configured,
        discoveredModels: upstreamModels,
        modelsLoaded: true,
        fetching: false,
        error: 'Network timeout',
      })
    ).toEqual([]);

    expect(
      findMissingConfiguredModels({
        modelEntries: configured,
        discoveredModels: attachDiscoveryCompleteness([...upstreamModels], 'partial'),
        modelsLoaded: true,
        fetching: false,
        error: '',
      })
    ).toEqual([]);

    expect(
      findMissingConfiguredModels({
        modelEntries: configured,
        discoveredModels: upstreamModels,
        modelsLoaded: true,
        fetching: false,
        error: '',
        multiCredentialBlocked: true,
      })
    ).toEqual([]);
  });

  it('removes only selected entry indexes and preserves duplicate-name siblings plus aliases/modalities/thinking on remaining entries', () => {
    const preservedEntry: ModelEntry = {
      name: 'gpt-4.1',
      alias: 'prod-4.1',
      forceMapping: true,
      inputModalities: ['text', 'image'],
      outputModalities: ['text'],
      thinking: { levels: ['low', 'high'] },
    };
    const removedDuplicateEntry: ModelEntry = {
      name: 'gpt-3.5-turbo',
      alias: 'production',
    };
    const keptDuplicateEntry: ModelEntry = {
      name: 'gpt-3.5-turbo',
      alias: 'development',
      inputModalities: ['text'],
    };

    const { nextEntries, removedCount } = removeConfiguredModelsByIndexes({
      modelEntries: [preservedEntry, removedDuplicateEntry, keptDuplicateEntry],
      indexesToRemove: new Set([1]),
    });

    expect(removedCount).toBe(1);
    expect(nextEntries).toEqual([preservedEntry, keptDuplicateEntry]);
    expect(nextEntries[0]).toBe(preservedEntry);
    expect(nextEntries[1]).toBe(keptDuplicateEntry);
  });

  it('falls back to a single empty row when all configured models are removed', () => {
    const { nextEntries, removedCount } = removeConfiguredModelsByIndexes({
      modelEntries: [
        { name: 'deprecated-a', alias: 'a' },
        { name: 'deprecated-b', alias: 'b' },
      ],
      indexesToRemove: new Set([0, 1]),
    });

    expect(removedCount).toBe(2);
    expect(nextEntries).toEqual([{ name: '', alias: '' }]);
  });
});
