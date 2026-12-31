const memoryStorage = new Map<string, string>();
Object.defineProperty(globalThis, 'localStorage', {
  configurable: true,
  value: {
    getItem: (key: string) => memoryStorage.get(key) ?? null,
    setItem: (key: string, value: string) => {
      memoryStorage.set(key, String(value));
    },
    removeItem: (key: string) => {
      memoryStorage.delete(key);
    },
  },
});
if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: globalThis,
  });
}
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as ApiModule from '@/services/api';

const mocks = vi.hoisted(() => ({
  fetchStoreLogoDataUrl: vi.fn(),
}));

vi.mock('@/services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof ApiModule>();
  return {
    ...actual,
    pluginStoreApi: {
      ...actual.pluginStoreApi,
      fetchStoreLogoDataUrl: mocks.fetchStoreLogoDataUrl,
    },
  };
});

import {
  clearPluginStoreLogoCacheForTests,
  usePluginStoreLogos,
} from './usePluginStoreLogos';

const TOKEN_A = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const TOKEN_B = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
}

const deferred = <T,>(): Deferred<T> => {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((yes) => {
    resolve = yes;
  });
  return { promise, resolve };
};

const SCOPE = { apiBase: '/console/api/v2/cpamp', managementKey: 'secret' };

function Probe({
  tokens,
  options,
}: {
  tokens: readonly string[];
  options: { active: boolean; sessionMode: string; requestScope?: typeof SCOPE };
}) {
  const logos = usePluginStoreLogos(tokens, options);
  return <div data-testid="logos">{JSON.stringify(logos)}</div>;
}

async function flushPromises() {
  for (let index = 0; index < 8; index += 1) {
    await Promise.resolve();
  }
}

describe('usePluginStoreLogos', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(() => {
    mocks.fetchStoreLogoDataUrl.mockReset();
    clearPluginStoreLogoCacheForTests();
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
    clearPluginStoreLogoCacheForTests();
  });

  it('does not fetch when inactive or outside manager_embedded', async () => {
    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A]}
          options={{ active: false, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).not.toHaveBeenCalled();

    await act(async () => {
      renderer!.update(
        <Probe tokens={[TOKEN_A]} options={{ active: true, sessionMode: 'external_panel' }} />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).not.toHaveBeenCalled();
  });

  it('fetches uncached tokens with bounded concurrency and serves them progressively', async () => {
    const pending = new Map<string, Deferred<string | null>>();
    mocks.fetchStoreLogoDataUrl.mockImplementation((token: string) => {
      const entry = deferred<string | null>();
      pending.set(token, entry);
      return entry.promise;
    });
    const tokens = Array.from({ length: 8 }, (_, index) =>
      index.toString(16).padStart(32, '0')
    );

    await act(async () => {
      renderer = create(
        <Probe
          tokens={tokens}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });

    expect(mocks.fetchStoreLogoDataUrl.mock.calls.length).toBeLessThanOrEqual(6);
    expect(mocks.fetchStoreLogoDataUrl.mock.calls.length).toBe(6);

    await act(async () => {
      pending.get(tokens[0]!)!.resolve('data:image/png;base64,AAAA');
      await flushPromises();
    });

    const logos = JSON.parse(
      renderer!.root.findByProps({ 'data-testid': 'logos' }).props.children as string
    ) as Record<string, string>;
    expect(logos[tokens[0]!]).toBe('data:image/png;base64,AAAA');
  });

  it('deduplicates tokens and serves cached hits synchronously on re-mount', async () => {
    mocks.fetchStoreLogoDataUrl.mockResolvedValue('data:image/png;base64,BBBB');
    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A, TOKEN_A, TOKEN_B]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledTimes(2);
    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledWith(
      TOKEN_A,
      SCOPE,
      expect.objectContaining({ sessionMode: 'manager_embedded' })
    );

    await act(async () => {
      renderer?.unmount();
      renderer = undefined;
    });
    mocks.fetchStoreLogoDataUrl.mockClear();

    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A, TOKEN_B]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).not.toHaveBeenCalled();
    const logos = JSON.parse(
      renderer!.root.findByProps({ 'data-testid': 'logos' }).props.children as string
    ) as Record<string, string>;
    expect(logos[TOKEN_A]).toBe('data:image/png;base64,BBBB');
    expect(logos[TOKEN_B]).toBe('data:image/png;base64,BBBB');
  });

  it('keeps caches separate per apiBase so connection switches never reuse another backend logo', async () => {
    mocks.fetchStoreLogoDataUrl.mockResolvedValue('data:image/png;base64,AAAA');
    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    mocks.fetchStoreLogoDataUrl.mockClear();
    mocks.fetchStoreLogoDataUrl.mockResolvedValue('data:image/png;base64,CCCC');

    await act(async () => {
      renderer!.update(
        <Probe
          tokens={[TOKEN_A]}
          options={{
            active: true,
            sessionMode: 'manager_embedded',
            requestScope: { apiBase: 'https://other.test/api/v2/cpamp', managementKey: 'secret' },
          }}
        />
      );
      await flushPromises();
    });

    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledTimes(1);
    const logos = JSON.parse(
      renderer!.root.findByProps({ 'data-testid': 'logos' }).props.children as string
    ) as Record<string, string>;
    expect(logos[TOKEN_A]).toBe('data:image/png;base64,CCCC');
  });

  it('publishes cached hits synchronously when switching back to previously visited tokens or apiBase', async () => {
    mocks.fetchStoreLogoDataUrl.mockImplementation(async (token: string) =>
      token === TOKEN_A ? 'data:image/png;base64,AAAA' : 'data:image/png;base64,BBBB'
    );
    const readLogos = () =>
      JSON.parse(
        renderer!.root.findByProps({ 'data-testid': 'logos' }).props.children as string
      ) as Record<string, string>;

    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(readLogos()[TOKEN_A]).toBe('data:image/png;base64,AAAA');

    await act(async () => {
      renderer!.update(
        <Probe
          tokens={[TOKEN_B]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(readLogos()[TOKEN_B]).toBe('data:image/png;base64,BBBB');

    mocks.fetchStoreLogoDataUrl.mockClear();
    await act(async () => {
      renderer!.update(
        <Probe
          tokens={[TOKEN_A]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).not.toHaveBeenCalled();
    expect(readLogos()[TOKEN_A]).toBe('data:image/png;base64,AAAA');
  });

  it('keeps in-flight fetches shared across unmount/remount and publishes results to joining consumers', async () => {
    const pending = deferred<string | null>();
    mocks.fetchStoreLogoDataUrl.mockReturnValue(pending.promise);

    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A]}
          options={{ active: true, sessionMode: 'manager_embedded', requestScope: SCOPE }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledTimes(1);

    // Unmount first consumer while request is still in flight (e.g. StrictMode / pagination).
    await act(async () => {
      renderer?.unmount();
      renderer = undefined;
    });

    // Mount second consumer joining the same in-flight request; must not trigger a duplicate fetch.
    await act(async () => {
      renderer = create(
        <Probe
          tokens={[TOKEN_A]}
          options={{
            active: true,
            sessionMode: 'manager_embedded',
            requestScope: { ...SCOPE, apiBase: `${SCOPE.apiBase}/` },
          }}
        />
      );
      await flushPromises();
    });
    expect(mocks.fetchStoreLogoDataUrl).toHaveBeenCalledTimes(1);

    await act(async () => {
      pending.resolve('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=');
      await flushPromises();
    });

    const logos = JSON.parse(
      renderer!.root.findByProps({ 'data-testid': 'logos' }).props.children as string
    ) as Record<string, string>;
    expect(logos[TOKEN_A]).toBe('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=');
  });
});
