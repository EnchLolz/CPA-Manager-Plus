import { useEffect } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { animate } from 'motion/mini';
import { RouteActivityContext, useIsRouteActive } from '@/router/routeActivity';
import { PageTransition } from './PageTransition';

const mocks = vi.hoisted(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  return {
    location: { pathname: '/usage-maintenance', key: 'preserved', search: '', hash: '', state: null },
  };
});

vi.mock('react-router-dom', () => ({ useLocation: () => mocks.location }));
vi.mock('motion/mini', () => ({
  animate: vi.fn(() => ({ finished: Promise.resolve(), stop: vi.fn() })),
}));

describe('PageTransition location identity', () => {
  let renderer: ReactTestRenderer | undefined;
  const render = () => (
    <PageTransition
      getTransitionVariant={() => 'none'}
      render={(location) => <p>{location.pathname}</p>}
    />
  );

  beforeEach(() => {
    mocks.location = {
      pathname: '/usage-maintenance',
      key: 'preserved',
      search: '',
      hash: '',
      state: null,
    };
    vi.mocked(animate).mockReset();
    vi.mocked(animate).mockImplementation(
      () =>
        ({
          finished: Promise.resolve(),
          stop: vi.fn(),
        }) as unknown as ReturnType<typeof animate>
    );
  });

  afterEach(async () => {
    await act(async () => renderer?.unmount());
    renderer = undefined;
    vi.unstubAllGlobals();
  });

  it('continues to update ordinary router navigation with a new history key', async () => {
    await act(async () => {
      renderer = create(render());
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'next' };
    await act(async () => {
      renderer!.update(render());
    });
    expect(renderer!.root.findByType('p').children).toEqual(['/model-prices']);
  });

  it('follows addresses typed by hand, which all share the default history key', async () => {
    mocks.location = { ...mocks.location, key: 'default' };
    await act(async () => {
      renderer = create(render());
    });
    for (const pathname of ['/model-prices', '/logs']) {
      mocks.location = { ...mocks.location, pathname, key: 'default' };
      await act(async () => {
        renderer!.update(render());
      });
      expect(renderer!.root.findByType('p').children).toEqual([pathname]);
    }
  });

  it('updates search-only navigation in place without remounting the page', async () => {
    let mounts = 0;
    const Page = ({ search }: { search: string }) => {
      useEffect(() => {
        mounts += 1;
      }, []);
      return <p>{search}</p>;
    };
    const renderSearch = () => (
      <PageTransition
        getTransitionVariant={() => 'none'}
        render={(location) => <Page search={location.search} />}
      />
    );

    await act(async () => {
      renderer = create(renderSearch());
    });
    mocks.location = { ...mocks.location, search: '?provider=codex', key: 'replace-1' };
    await act(async () => {
      renderer!.update(renderSearch());
    });
    expect(renderer!.root.findByType('p').children).toEqual(['?provider=codex']);

    // Returning to the entry URL must reach the page too, not just differ from it.
    mocks.location = { ...mocks.location, search: '', key: 'replace-2' };
    await act(async () => {
      renderer!.update(renderSearch());
    });
    expect(renderer!.root.findByType('p').children).toEqual([]);
    expect(mounts).toBe(1);
  });

  it('lets the exiting page keep its latest search during a page transition', async () => {
    // An exiting page that sees its entry URL again would write it back and
    // hijack the navigation (e.g. useSearchParams state sync).
    const renderAnimated = () => (
      <PageTransition
        getTransitionVariant={() => 'vertical'}
        render={(location) => <p>{`${location.pathname}${location.search}`}</p>}
      />
    );

    await act(async () => {
      renderer = create(renderAnimated());
    });
    mocks.location = { ...mocks.location, search: '?time_range=7d', key: 'replace-1' };
    await act(async () => {
      renderer!.update(renderAnimated());
    });
    mocks.location = { ...mocks.location, pathname: '/logs', search: '', key: 'push-1' };
    await act(async () => {
      renderer!.update(renderAnimated());
    });

    expect(renderer!.root.findAllByType('p').map((node) => node.children[0])).toEqual([
      '/usage-maintenance?time_range=7d',
      '/logs',
    ]);
  });

  it('runs vertical transitions with restrained duration and travel distance', async () => {
    const renderVertical = () => (
      <PageTransition
        getTransitionVariant={() => 'vertical'}
        render={(location) => <p>{location.pathname}</p>}
      />
    );
    const createNodeMock = () => ({
      style: { removeProperty: vi.fn() },
    });

    await act(async () => {
      renderer = create(renderVertical(), { createNodeMock });
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'push-vertical' };
    await act(async () => {
      renderer!.update(renderVertical());
    });

    const calls = vi.mocked(animate).mock.calls;
    expect(calls).toHaveLength(2);
    expect(calls.map((call) => call[2])).toEqual([
      expect.objectContaining({ duration: 0.16 }),
      expect.objectContaining({ duration: 0.16 }),
    ]);
    expect(calls[0][1]).toMatchObject({
      transform: ['translate3d(0px, 0px, 0px)', 'translate3d(0px, -10px, 0px)'],
      opacity: [1, 0],
    });
    expect(calls[1][1]).toMatchObject({
      transform: ['translate3d(0px, 10px, 0px)', 'translate3d(0px, 0px, 0px)'],
      opacity: [0, 1],
    });
  });

  it('settles immediately without animating when reduced motion is preferred', async () => {
    vi.stubGlobal('window', {
      matchMedia: (query: string) => ({
        matches: query === '(prefers-reduced-motion: reduce)',
      }),
    });

    const renderVertical = () => (
      <PageTransition
        getTransitionVariant={() => 'vertical'}
        render={(location) => <p>{location.pathname}</p>}
      />
    );

    await act(async () => {
      renderer = create(renderVertical());
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'push-reduced' };
    await act(async () => {
      renderer!.update(renderVertical());
    });

    expect(animate).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByType('p').map((node) => node.children[0])).toEqual([
      '/model-prices',
    ]);
    expect(renderer!.root.findByProps({ className: 'page-transition' })).toBeTruthy();
  });

  it('settles synchronously when transition variant is none', () => {
    act(() => {
      renderer = create(render());
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'sync-none' };
    act(() => {
      renderer!.update(render());
    });
    expect(animate).not.toHaveBeenCalled();
    expect(renderer!.root.findByType('p').children).toEqual(['/model-prices']);
    expect(renderer!.root.findByProps({ className: 'page-transition' })).toBeTruthy();
  });

  it('immediately collapses without exiting animation when navigating to and from an empty retained route', () => {
    const renderWithRetained = () => (
      <PageTransition
        getTransitionVariant={() => 'vertical'}
        render={(location) =>
          location.pathname === '/api-keys' || location.pathname === '/config'
            ? null
            : <p>{location.pathname}</p>
        }
      />
    );
    const createNodeMock = () => ({
      style: { removeProperty: vi.fn() },
    });

    act(() => {
      renderer = create(renderWithRetained(), { createNodeMock });
    });
    expect(renderer!.root.findByProps({ className: 'page-transition' })).toBeTruthy();

    // Non-empty route -> null-rendering retained route: immediate empty class, no exit layer or animation.
    mocks.location = { ...mocks.location, pathname: '/api-keys', key: 'to-retained' };
    act(() => {
      renderer!.update(renderWithRetained());
    });
    expect(animate).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByType('p')).toHaveLength(0);
    expect(
      renderer!.root.findByProps({ className: 'page-transition page-transition--empty' })
    ).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ className: 'page-transition__layer page-transition__layer--exit' })
    ).toHaveLength(0);

    // Empty retained route -> another empty retained route: stays empty without animating.
    mocks.location = { ...mocks.location, pathname: '/config', key: 'retained-to-retained' };
    act(() => {
      renderer!.update(renderWithRetained());
    });
    expect(animate).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByType('p')).toHaveLength(0);
    expect(
      renderer!.root.findByProps({ className: 'page-transition page-transition--empty' })
    ).toBeTruthy();

    // Empty retained route -> non-empty route: immediate non-empty render, no empty exit layer or animation.
    mocks.location = { ...mocks.location, pathname: '/oauth', key: 'from-retained' };
    act(() => {
      renderer!.update(renderWithRetained());
    });
    expect(animate).not.toHaveBeenCalled();
    expect(renderer!.root.findAllByType('p').map((node) => node.children[0])).toEqual(['/oauth']);
    expect(renderer!.root.findByProps({ className: 'page-transition' })).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ className: 'page-transition__layer page-transition__layer--exit' })
    ).toHaveLength(0);
  });

  it('cancels an active transition immediately when navigating to an empty retained route', () => {
    const stop = vi.fn();
    vi.mocked(animate).mockImplementation(
      () =>
        ({
          finished: new Promise(() => undefined),
          stop,
        }) as unknown as ReturnType<typeof animate>
    );
    const renderWithRetained = () => (
      <PageTransition
        getTransitionVariant={() => 'vertical'}
        render={(location) => (location.pathname === '/api-keys' ? null : <p>{location.pathname}</p>)}
      />
    );
    const createNodeMock = () => ({
      style: { removeProperty: vi.fn() },
    });

    act(() => {
      renderer = create(renderWithRetained(), { createNodeMock });
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'start-anim' };
    act(() => {
      renderer!.update(renderWithRetained());
    });
    expect(animate).toHaveBeenCalledTimes(2);

    mocks.location = { ...mocks.location, pathname: '/api-keys', key: 'interrupt-to-empty' };
    act(() => {
      renderer!.update(renderWithRetained());
    });
    expect(stop).toHaveBeenCalledTimes(2);
    expect(renderer!.root.findAllByType('p')).toHaveLength(0);
    expect(
      renderer!.root.findByProps({ className: 'page-transition page-transition--empty' })
    ).toBeTruthy();
    expect(
      renderer!.root.findAllByProps({ className: 'page-transition__layer page-transition__layer--exit' })
    ).toHaveLength(0);
  });

  it('applies route-enter class on non-animated switches without replaying on search changes or initial mount', async () => {
    await act(async () => {
      renderer = create(render());
    });
    const initialLayer = renderer!.root.findByProps({ 'aria-hidden': false });
    expect(initialLayer.props.className).toBe('page-transition__layer');

    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'route-enter-1' };
    await act(async () => {
      renderer!.update(render());
    });
    const enteredLayer = renderer!.root.findByProps({ 'aria-hidden': false });
    expect(enteredLayer.props.className).toBe(
      'page-transition__layer page-transition__layer--enter'
    );

    // Same-pathname search updates keep the existing layer instance without remounting.
    mocks.location = {
      ...mocks.location,
      pathname: '/model-prices',
      search: '?q=gpt',
      key: 'route-enter-search',
    };
    await act(async () => {
      renderer!.update(render());
    });
    const updatedLayer = renderer!.root.findByProps({ 'aria-hidden': false });
    expect(updatedLayer).toBe(enteredLayer);
    expect(updatedLayer.props.className).toBe(
      'page-transition__layer page-transition__layer--enter'
    );
  });

  it('omits route-enter class when reduced motion is preferred or JS animation runs', async () => {
    vi.stubGlobal('window', {
      matchMedia: (query: string) => ({
        matches: query === '(prefers-reduced-motion: reduce)',
      }),
    });

    await act(async () => {
      renderer = create(render());
    });
    mocks.location = { ...mocks.location, pathname: '/model-prices', key: 'reduced-enter' };
    await act(async () => {
      renderer!.update(render());
    });
    expect(renderer!.root.findByProps({ 'aria-hidden': false }).props.className).toBe(
      'page-transition__layer'
    );

    await act(async () => renderer?.unmount());
    renderer = undefined;
    vi.unstubAllGlobals();

    const createNodeMock = () => ({ style: { removeProperty: vi.fn() } });
    const renderIos = () => (
      <PageTransition
        getTransitionVariant={() => 'ios'}
        render={(location) => <p>{location.pathname}</p>}
      />
    );
    mocks.location = { pathname: '/ai-providers', key: 'ios-1', search: '', hash: '', state: null };
    await act(async () => {
      renderer = create(renderIos(), { createNodeMock });
    });
    mocks.location = {
      pathname: '/ai-providers/openai/new',
      key: 'ios-2',
      search: '',
      hash: '',
      state: null,
    };
    await act(async () => {
      renderer!.update(renderIos());
    });
    const activeIosLayer = renderer!.root.findByProps({ 'aria-hidden': false });
    expect(activeIosLayer.props.className).toBe('page-transition__layer');
  });

  it('applies route-enter class when returning from an empty retained or hot route', () => {
    const renderWithEmpty = () => (
      <PageTransition
        getTransitionVariant={() => 'none'}
        render={(location) =>
          location.pathname === '/' ? null : <p>{location.pathname}</p>
        }
      />
    );
    mocks.location = { pathname: '/', key: 'hot-1', search: '', hash: '', state: null };
    act(() => {
      renderer = create(renderWithEmpty());
    });
    expect(
      renderer!.root.findByProps({ className: 'page-transition page-transition--empty' })
    ).toBeTruthy();

    mocks.location = { pathname: '/system', key: 'non-hot-1', search: '', hash: '', state: null };
    act(() => {
      renderer!.update(renderWithEmpty());
    });
    expect(renderer!.root.findByProps({ 'aria-hidden': false }).props.className).toBe(
      'page-transition__layer page-transition__layer--enter'
    );
  });

  it('skips scrollTo while suppressScroll is true while still saving exiting scroll offset', () => {
    const scrollTo = vi.fn();
    const scrollState = { scrollTop: 320, scrollTo };
    const scrollContainer = scrollState as unknown as HTMLElement;
    const scrollContainerRef = { current: scrollContainer };
    const renderWithSuppress = (suppressScroll: boolean) => (
      <PageTransition
        getTransitionVariant={() => 'none'}
        scrollContainerRef={scrollContainerRef}
        suppressScroll={suppressScroll}
        render={(location) => (suppressScroll ? null : <p>{location.pathname}</p>)}
      />
    );

    mocks.location = { pathname: '/system', key: 'sys-1', search: '', hash: '', state: null };
    act(() => {
      renderer = create(renderWithSuppress(false));
    });

    // Navigating to a HotRouteHost-owned route saves /system scrollTop=320 without resetting container.
    mocks.location = { pathname: '/', key: 'hot-1', search: '', hash: '', state: null };
    act(() => {
      renderer!.update(renderWithSuppress(true));
    });
    expect(scrollTo).not.toHaveBeenCalled();

    // Navigating back to the previous history entry restores saved scrollTop=320.
    scrollState.scrollTop = 0;
    mocks.location = { pathname: '/system', key: 'sys-1', search: '', hash: '', state: null };
    act(() => {
      renderer!.update(renderWithSuppress(false));
    });
    expect(scrollTo).toHaveBeenCalledWith({ top: 320, left: 0, behavior: 'auto' });
  });

  it('preserves exiting scroll offset across ios forward and backward transitions', async () => {
    const scrollTo = vi.fn((options?: ScrollToOptions) => {
      if (typeof options?.top === 'number') {
        scrollState.scrollTop = options.top;
      }
    });
    const scrollState = { scrollTop: 420, scrollTo };
    const scrollContainer = scrollState as unknown as HTMLElement;
    const scrollContainerRef = { current: scrollContainer };
    const createNodeMock = () => ({ style: { removeProperty: vi.fn() } });
    const renderIos = () => (
      <PageTransition
        getTransitionVariant={() => 'ios'}
        scrollContainerRef={scrollContainerRef}
        render={(location) => <p>{location.pathname}</p>}
      />
    );

    mocks.location = { pathname: '/ai-providers', key: 'ios-list', search: '', hash: '', state: null };
    await act(async () => {
      renderer = create(renderIos(), { createNodeMock });
    });

    // Forward iOS push from a scrolled list must keep scrollTop=420 for exitBaseY and back restoration.
    mocks.location = {
      pathname: '/ai-providers/openai/new',
      key: 'ios-detail',
      search: '',
      hash: '',
      state: null,
    };
    await act(async () => {
      renderer!.update(renderIos());
    });

    const forwardCalls = vi.mocked(animate).mock.calls;
    expect(forwardCalls).toHaveLength(2);
    expect(forwardCalls[0][1]).toMatchObject({
      transform: ['translate3d(0%, -420px, 0px)', 'translate3d(-30%, -420px, 0px)'],
    });
    expect(scrollTo).toHaveBeenCalledWith({ top: 0, left: 0, behavior: 'auto' });
    expect(scrollState.scrollTop).toBe(0);

    // Backward iOS pop restores the saved 420 scroll offset rather than 0.
    scrollTo.mockClear();
    mocks.location = { pathname: '/ai-providers', key: 'ios-list', search: '', hash: '', state: null };
    await act(async () => {
      renderer!.update(renderIos());
    });
    expect(scrollTo).toHaveBeenCalledWith({ top: 420, left: 0, behavior: 'auto' });
    expect(scrollState.scrollTop).toBe(420);
  });

  it('preserves scrollTop on same-pathname search and hash updates', async () => {
    const scrollTo = vi.fn((options?: ScrollToOptions) => {
      if (typeof options?.top === 'number') {
        scrollState.scrollTop = options.top;
      }
    });
    const scrollState = { scrollTop: 300, scrollTo };
    const scrollContainer = scrollState as unknown as HTMLElement;
    const scrollContainerRef = { current: scrollContainer };
    const renderWithScroll = () => (
      <PageTransition
        getTransitionVariant={() => 'none'}
        scrollContainerRef={scrollContainerRef}
        render={(location) => <p>{`${location.pathname}${location.search}${location.hash}`}</p>}
      />
    );

    mocks.location = { pathname: '/', key: 'tab-a', search: '?tab=a', hash: '', state: null };
    await act(async () => {
      renderer = create(renderWithScroll());
    });

    mocks.location = { pathname: '/', key: 'tab-b', search: '?tab=b', hash: '', state: null };
    await act(async () => {
      renderer!.update(renderWithScroll());
    });
    expect(scrollTo).not.toHaveBeenCalled();
    expect(scrollState.scrollTop).toBe(300);

    mocks.location = { pathname: '/', key: 'tab-b-hash', search: '?tab=b', hash: '#details', state: null };
    await act(async () => {
      renderer!.update(renderWithScroll());
    });
    expect(scrollTo).not.toHaveBeenCalled();
    expect(scrollState.scrollTop).toBe(300);
    expect(renderer!.root.findByType('p').children).toEqual(['/?tab=b#details']);
  });

  it('marks stacked and exiting layers inactive via RouteActivityContext while keeping current layer active', async () => {
    let activeResolvers: Array<() => void> = [];
    vi.mocked(animate).mockImplementation(() => {
      const finished = new Promise<void>((resolve) => {
        activeResolvers.push(resolve);
      });
      return { finished, stop: vi.fn() } as unknown as ReturnType<typeof animate>;
    });
    const createNodeMock = () => ({
      style: { removeProperty: vi.fn() },
    });

    function RouteProbe({ path }: { path: string }) {
      const active = useIsRouteActive();
      return (
        <span data-path={path} data-active={String(active)}>
          {path}
        </span>
      );
    }

    const renderIos = (parentActive = true) => (
      <RouteActivityContext.Provider value={parentActive}>
        <PageTransition
          getRouteOrder={(pathname) => (pathname === '/ai-providers' ? 1 : 2)}
          getTransitionVariant={() => 'ios'}
          render={(location) => <RouteProbe path={location.pathname} />}
        />
      </RouteActivityContext.Provider>
    );

    mocks.location = { pathname: '/ai-providers', key: 'list', search: '', hash: '', state: null };
    await act(async () => {
      renderer = create(renderIos(), { createNodeMock });
    });
    expect(renderer!.root.findByProps({ 'data-path': '/ai-providers' }).props['data-active']).toBe(
      'true'
    );

    // Forward iOS push: /ai-providers becomes exiting -> stacked; /ai-providers/openai/edit is current
    mocks.location = {
      pathname: '/ai-providers/openai/edit',
      key: 'edit',
      search: '',
      hash: '',
      state: null,
    };
    await act(async () => {
      renderer!.update(renderIos());
    });
    expect(animate).toHaveBeenCalledTimes(2);
    expect(renderer!.root.findByProps({ 'data-path': '/ai-providers' }).props['data-active']).toBe(
      'false'
    );
    expect(
      renderer!.root.findByProps({ 'data-path': '/ai-providers/openai/edit' }).props['data-active']
    ).toBe('true');

    // After transition completes, stacked /ai-providers stays mounted but remains inactive
    const forwardResolvers = activeResolvers;
    activeResolvers = [];
    await act(async () => {
      forwardResolvers.forEach((resolve) => resolve());
      await Promise.resolve();
    });
    expect(renderer!.root.findByProps({ 'data-path': '/ai-providers' }).props['data-active']).toBe(
      'false'
    );
    expect(
      renderer!.root.findByProps({ 'data-path': '/ai-providers/openai/edit' }).props['data-active']
    ).toBe('true');

    // Returning to stacked /ai-providers restores its RouteActivityContext to active
    mocks.location = { pathname: '/ai-providers', key: 'list', search: '', hash: '', state: null };
    await act(async () => {
      renderer!.update(renderIos());
    });
    expect(renderer!.root.findByProps({ 'data-path': '/ai-providers' }).props['data-active']).toBe(
      'true'
    );
    expect(
      renderer!.root.findAllByProps({ 'data-path': '/ai-providers/openai/edit' })
    ).toHaveLength(0);

    // Parent inactivity still propagates to the current layer
    await act(async () => {
      renderer!.update(renderIos(false));
    });
    expect(renderer!.root.findByProps({ 'data-path': '/ai-providers' }).props['data-active']).toBe(
      'false'
    );
  });
});
