import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useLogFilters, type UseLogFiltersReturn } from './useLogFilters';
import type { ParsedLogLine } from './logTypes';

interface MemoryStorage {
  store: Map<string, string>;
  storage: {
    getItem: (key: string) => string | null;
    setItem: (key: string, value: string) => void;
    removeItem: (key: string) => void;
    clear: () => void;
  };
}

function createMemoryStorage(): MemoryStorage {
  const store = new Map<string, string>();
  return {
    store,
    storage: {
      getItem: (key: string) => store.get(key) ?? null,
      setItem: (key: string, value: string) => {
        store.set(key, String(value));
      },
      removeItem: (key: string) => {
        store.delete(key);
      },
      clear: () => {
        store.clear();
      },
    },
  };
}

let current: UseLogFiltersReturn | null = null;

function Harness({ parsedLines }: { parsedLines: ParsedLogLine[] }) {
  const value = useLogFilters({ parsedLines });
  useEffect(() => {
    current = value;
  }, [value]);
  return null;
}

describe('useLogFilters path filter persistence', () => {
  let memory: MemoryStorage;
  let renderer: ReactTestRenderer | undefined;

  beforeEach(() => {
    memory = createMemoryStorage();
    current = null;
    vi.stubGlobal('window', { localStorage: memory.storage });
  });

  afterEach(() => {
    if (renderer) {
      act(() => renderer?.unmount());
      renderer = undefined;
    }
    current = null;
    vi.unstubAllGlobals();
  });

  it('preserves persisted path filters when logs rotate or become empty and keeps them visible with zero counts', () => {
    memory.store.set('logsPage.pathFilters', JSON.stringify(['/api/old']));

    act(() => {
      renderer = create(
        <Harness
          parsedLines={[
            { raw: '/api/new-0', path: '/api/new', message: 'ok' },
            { raw: '/api/new-1', path: '/api/new', message: 'ok' },
          ]}
        />
      );
    });

    expect(current?.pathFilters).toEqual(['/api/old']);
    expect(current?.pathFilterSet.has('/api/old')).toBe(true);
    expect(current?.hasStructuredFilters).toBe(true);
    expect(current?.pathOptions).toEqual([
      { path: '/api/new', count: 2 },
      { path: '/api/old', count: 0 },
    ]);
    expect(memory.store.get('logsPage.pathFilters')).toBe(JSON.stringify(['/api/old']));

    act(() => {
      renderer?.update(<Harness parsedLines={[]} />);
    });

    expect(current?.pathFilters).toEqual(['/api/old']);
    expect(current?.pathOptions).toEqual([{ path: '/api/old', count: 0 }]);
    expect(memory.store.get('logsPage.pathFilters')).toBe(JSON.stringify(['/api/old']));

    act(() => {
      current?.togglePathFilter('/api/old');
    });

    expect(current?.pathFilters).toEqual([]);
    expect(memory.store.get('logsPage.pathFilters')).toBe('[]');
  });

  it('keeps a selected path visible with its actual count even when outside the top path options', () => {
    const lines: ParsedLogLine[] = [];
    for (let index = 0; index < 13; index += 1) {
      const path = `/api/p${String(index).padStart(2, '0')}`;
      const count = index === 12 ? 1 : 5;
      for (let entry = 0; entry < count; entry += 1) {
        lines.push({ raw: `${path}-${entry}`, path, message: 'ok' });
      }
    }
    memory.store.set('logsPage.pathFilters', JSON.stringify(['/api/p12']));

    act(() => {
      renderer = create(<Harness parsedLines={lines} />);
    });

    expect(current?.pathOptions).toHaveLength(13);
    expect(current?.pathOptions).toContainEqual({ path: '/api/p12', count: 1 });
  });

  it('normalizes malformed persisted path filters without throwing', () => {
    memory.store.set('logsPage.pathFilters', JSON.stringify({ path: '/api/old' }));

    act(() => {
      renderer = create(
        <Harness
          parsedLines={[{ raw: '/api/new-0', path: '/api/new', message: 'ok' }]}
        />
      );
    });

    expect(current?.pathFilters).toEqual([]);
    expect(current?.pathOptions).toEqual([{ path: '/api/new', count: 1 }]);

    act(() => {
      current?.togglePathFilter('/api/new');
    });

    expect(current?.pathFilters).toEqual(['/api/new']);
  });

  it('normalizes malformed persisted method and status filters without throwing', () => {
    memory.store.set('logsPage.methodFilters', JSON.stringify(123));
    memory.store.set('logsPage.statusFilters', JSON.stringify({ status: '5xx' }));

    act(() => {
      renderer = create(
        <Harness
          parsedLines={[{ raw: 'GET /api/ok 200', method: 'GET', statusCode: 200, message: 'ok' }]}
        />
      );
    });

    expect(current?.methodFilters).toEqual([]);
    expect(current?.statusFilters).toEqual([]);

    act(() => {
      current?.toggleMethodFilter('GET');
      current?.toggleStatusFilter('2xx');
    });

    expect(current?.methodFilters).toEqual(['GET']);
    expect(current?.statusFilters).toEqual(['2xx']);
  });
});
