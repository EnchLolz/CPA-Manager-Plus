import { useEffect, useState } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { MemoryRouter, useLocation, useNavigate, type NavigateFunction } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { usePageTransitionLayer } from '@/components/common/PageTransitionLayer';
import { triggerHeaderRefresh, useHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { useIsRouteActive } from '@/router/routeActivity';
import {
  HotRouteHost,
  isDesktopHotRoutesViewport,
  reconcileHotRouteSlots,
  type HotRouteSlotEntry,
} from './HotRouteHost';

describe('reconcileHotRouteSlots', () => {
  it('preserves insertion order, enforces LRU eviction, and protects pinned routes', () => {
    let slots: HotRouteSlotEntry[] = [];
    slots = reconcileHotRouteSlots(slots, '/', 3, 1);
    slots = reconcileHotRouteSlots(slots, '/accounts', 3, 2);
    slots = reconcileHotRouteSlots(slots, '/monitoring', 3, 3);
    expect(slots.map((s) => s.routeKey)).toEqual(['/', '/accounts', '/monitoring']);

    // Adding a 4th route evicts /accounts (oldest non-pinned), never pinned '/'.
    slots = reconcileHotRouteSlots(slots, '/usage-analytics', 3, 4);
    expect(slots.map((s) => s.routeKey)).toEqual(['/', '/monitoring', '/usage-analytics']);

    // Touching /monitoring bumps its recency without changing its array order.
    slots = reconcileHotRouteSlots(slots, '/monitoring', 3, 5);
    expect(slots.map((s) => s.routeKey)).toEqual(['/', '/monitoring', '/usage-analytics']);

    // Adding /model-prices now evicts /usage-analytics (older than bumped /monitoring).
    slots = reconcileHotRouteSlots(slots, '/model-prices', 3, 6);
    expect(slots.map((s) => s.routeKey)).toEqual(['/', '/monitoring', '/model-prices']);

    // Non-hot routes leave retained slots untouched.
    slots = reconcileHotRouteSlots(slots, '/system', 3, 7);
    expect(slots.map((s) => s.routeKey)).toEqual(['/', '/monitoring', '/model-prices']);
  });
});

describe('isDesktopHotRoutesViewport', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('defaults to enabled when matchMedia is unavailable and disables on mobile/coarse viewports', () => {
    vi.stubGlobal('window', {});
    expect(isDesktopHotRoutesViewport()).toBe(true);

    vi.stubGlobal('window', {
      matchMedia: (query: string) => ({
        matches: query === '(max-width: 900px)',
      }),
    });
    expect(isDesktopHotRoutesViewport()).toBe(false);

    vi.stubGlobal('window', {
      matchMedia: (query: string) => ({
        matches: query === '(pointer: coarse)',
      }),
    });
    expect(isDesktopHotRoutesViewport()).toBe(false);

    vi.stubGlobal('window', {
      matchMedia: () => ({ matches: false }),
    });
    expect(isDesktopHotRoutesViewport()).toBe(true);
  });
});

describe('HotRouteHost', () => {
  let renderer: ReactTestRenderer | undefined;
  let navigate: NavigateFunction;

  function NavBridge() {
    const routerNavigate = useNavigate();
    useEffect(() => {
      navigate = routerNavigate;
    }, [routerNavigate]);
    return null;
  }

  beforeEach(() => {
    vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
    vi.stubGlobal('CSS', {
      supports: (prop: string, value: string) =>
        prop === 'content-visibility' && value === 'hidden',
    });
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => renderer?.unmount());
      renderer = undefined;
    }
    vi.unstubAllGlobals();
  });
  it('retains state, freezes router context, avoids parked body re-renders, and gates activity + header refresh', async () => {
    const onSlotRenderRoute = vi.fn<(path: string) => void>();
    const bodyCommitCounts: Record<string, number> = {};
    const mountCounts: Record<string, number> = {};
    const unmountCounts: Record<string, number> = {};
    const refreshCalls: string[] = [];

    function FrozenLocationProbe({ id }: { id: string }) {
      const loc = useLocation();
      return (
        <span
          data-testid={`loc-${id}`}
          data-pathname={loc.pathname}
          data-search={loc.search}
        />
      );
    }

    function PureParkedBody({ id }: { id: string }) {
      const [counter, setCounter] = useState(0);
      useEffect(() => {
        bodyCommitCounts[id] = (bodyCommitCounts[id] ?? 0) + 1;
      });
      useEffect(() => {
        mountCounts[id] = (mountCounts[id] ?? 0) + 1;
        return () => {
          unmountCounts[id] = (unmountCounts[id] ?? 0) + 1;
        };
      }, [id]);
      return (
        <button type="button" data-testid={`inc-${id}`} onClick={() => setCounter((c) => c + 1)}>
          {counter}
        </button>
      );
    }

    function ActivityProbe({ id }: { id: string }) {
      const isRouteActive = useIsRouteActive();
      const layer = usePageTransitionLayer();
      useHeaderRefresh(() => {
        refreshCalls.push(id);
      });
      return (
        <span
          data-testid={`activity-${id}`}
          data-active={String(isRouteActive)}
          data-layer-current={String(layer?.isCurrentLayer)}
        />
      );
    }

    function ObservedPage({ id }: { id: string }) {
      return (
        <div data-testid={`page-${id}`}>
          <FrozenLocationProbe id={id} />
          <ActivityProbe id={id} />
          <PureParkedBody id={id} />
        </div>
      );
    }

    function Harness({
      resetScope = 'scope-a',
      enabled = true,
      parentTick = 0,
      maxSlots = 5,
      scrollContainerRef,
    }: {
      resetScope?: string;
      enabled?: boolean;
      parentTick?: number;
      maxSlots?: number;
      scrollContainerRef?: React.RefObject<HTMLElement | null>;
    }) {
      const location = useLocation();
      return (
        <div data-tick={parentTick}>
          <NavBridge />
          <HotRouteHost
            enabled={enabled}
            resetScope={resetScope}
            routePath={location.pathname}
            scrollContainerRef={scrollContainerRef}
            maxSlots={maxSlots}
            renderRoute={(slotLocation) => {
              const path = slotLocation.pathname === '/dashboard' ? '/' : slotLocation.pathname;
              onSlotRenderRoute(path);
              if (path === '/') return <ObservedPage id="dashboard" />;
              if (path === '/accounts') return <ObservedPage id="accounts" />;
              if (path === '/monitoring') return <ObservedPage id="monitoring" />;
              return null;
            }}
          />
        </div>
      );
    }

    const scrollEl = {
      scrollTop: 0,
      scrollTo: vi.fn((opts: { top: number }) => {
        scrollEl.scrollTop = opts.top;
      }),
    };
    const scrollContainerRef = { current: scrollEl as unknown as HTMLElement };

    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/']}>
          <Harness scrollContainerRef={scrollContainerRef} />
        </MemoryRouter>
      );
    });

    // Increment local state & scroll on dashboard, verify header refresh targets dashboard.
    await act(async () => {
      renderer!.root.findByProps({ 'data-testid': 'inc-dashboard' }).props.onClick();
    });
    expect(renderer!.root.findByProps({ 'data-testid': 'inc-dashboard' }).children).toEqual(['1']);
    scrollEl.scrollTop = 420;
    await triggerHeaderRefresh();
    expect(refreshCalls).toEqual(['dashboard']);

    // Navigate to /accounts -> dashboard is parked (inactive), scroll saved=420, accounts starts at 0.
    await act(async () => {
      navigate('/accounts');
    });
    expect(scrollEl.scrollTop).toBe(0);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-dashboard' }).props['data-pathname']
    ).toBe('/');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'activity-dashboard' }).props['data-active']
    ).toBe('false');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'activity-dashboard' }).props[
        'data-layer-current'
      ]
    ).toBe('false');

    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-accounts' }).props['data-pathname']
    ).toBe('/accounts');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'activity-accounts' }).props['data-active']
    ).toBe('true');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'activity-accounts' }).props['data-layer-current']
    ).toBe('true');

    // Header refresh now targets ONLY accounts.
    refreshCalls.length = 0;
    await triggerHeaderRefresh();
    expect(refreshCalls).toEqual(['accounts']);

    // Snapshot render/commit counts of parked dashboard before unrelated navigations.
    const dashboardSlotCallsWhileParked = onSlotRenderRoute.mock.calls.filter(
      ([path]) => path === '/'
    ).length;
    const dashboardBodyCommitsWhileParked = bodyCommitCounts.dashboard;
    scrollEl.scrollTop = 180;

    await act(async () => {
      navigate('/accounts?provider=codex');
    });
    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-accounts' }).props['data-search']
    ).toBe('?provider=codex');
    expect(mountCounts.accounts).toBe(1);
    // Parked dashboard slot body performs ZERO re-renders and renderRoute is never called for it.
    expect(
      onSlotRenderRoute.mock.calls.filter(([path]) => path === '/').length
    ).toBe(dashboardSlotCallsWhileParked);
    expect(bodyCommitCounts.dashboard).toBe(dashboardBodyCommitsWhileParked);

    await act(async () => {
      navigate('/monitoring');
    });
    expect(
      onSlotRenderRoute.mock.calls.filter(([path]) => path === '/').length
    ).toBe(dashboardSlotCallsWhileParked);
    expect(bodyCommitCounts.dashboard).toBe(dashboardBodyCommitsWhileParked);
    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-dashboard' }).props['data-pathname']
    ).toBe('/');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-accounts' }).props['data-pathname']
    ).toBe('/accounts');
    expect(
      renderer!.root.findByProps({ 'data-testid': 'loc-accounts' }).props['data-search']
    ).toBe('?provider=codex');

    // Navigating to a non-hot route parks all hot slots and clears header refresh.
    await act(async () => {
      navigate('/system');
    });
    refreshCalls.length = 0;
    await triggerHeaderRefresh();
    expect(refreshCalls).toEqual([]);
    expect(
      renderer!.root.findByProps({ 'data-hot-route': '/monitoring' }).props['data-hot-route-active']
    ).toBe('false');

    // Returning to '/' reuses its slot with preserved state (1) and restores scrollTop=420!
    await act(async () => {
      navigate('/');
    });
    expect(mountCounts.dashboard).toBe(1);
    expect(renderer!.root.findByProps({ 'data-testid': 'inc-dashboard' }).children).toEqual(['1']);
    expect(scrollEl.scrollTop).toBe(420);

    refreshCalls.length = 0;
    await triggerHeaderRefresh();
    expect(refreshCalls).toEqual(['dashboard']);

    // Returning to /accounts restores scrollTop=180.
    await act(async () => {
      navigate('/accounts');
    });
    expect(scrollEl.scrollTop).toBe(180);

    // Changing resetScope synchronously unmounts ALL cached slots (zero cross-session leak).
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/accounts']}>
          <Harness resetScope="scope-b" scrollContainerRef={scrollContainerRef} />
        </MemoryRouter>
      );
    });
    expect(unmountCounts.dashboard).toBe(1);
    expect(unmountCounts.accounts).toBe(1);
    expect(unmountCounts.monitoring).toBe(1);
    expect(renderer!.root.findAllByProps({ 'data-hot-route': '/' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-hot-route': '/monitoring' })).toHaveLength(0);
    expect(renderer!.root.findAllByProps({ 'data-hot-route': '/accounts' })).toHaveLength(1);
  });

  it('sets inert on inactive slots only when content-visibility: hidden is unsupported, and unmounts when disabled', async () => {
    function Harness({ enabled }: { enabled: boolean }) {
      const location = useLocation();
      return (
        <>
          <NavBridge />
          <HotRouteHost
            enabled={enabled}
            resetScope="scope"
            routePath={location.pathname}
            renderRoute={(loc) => <p>{loc.pathname}</p>}
          />
        </>
      );
    }

    // Modern browser: content-visibility: hidden supported -> inert is omitted.
    await act(async () => {
      renderer = create(
        <MemoryRouter initialEntries={['/']}>
          <Harness enabled />
        </MemoryRouter>
      );
    });
    await act(async () => {
      navigate('/accounts');
    });
    expect(renderer!.root.findByProps({ 'data-hot-route': '/' }).props.inert).toBeUndefined();
    expect(renderer!.root.findByProps({ 'data-hot-route': '/' }).props['aria-hidden']).toBe(true);

    // Legacy fallback: CSS.supports('content-visibility', 'hidden') === false -> inert=true.
    vi.stubGlobal('CSS', { supports: () => false });
    await act(async () => {
      navigate('/monitoring');
    });
    expect(renderer!.root.findByProps({ 'data-hot-route': '/' }).props.inert).toBe(true);
    expect(renderer!.root.findByProps({ 'data-hot-route': '/accounts' }).props.inert).toBe(true);
    expect(
      renderer!.root.findByProps({ 'data-hot-route': '/monitoring' }).props.inert
    ).toBeUndefined();

    // Disabling (e.g. mobile viewport) renders nothing and releases all retained slots.
    await act(async () => {
      renderer!.update(
        <MemoryRouter initialEntries={['/monitoring']}>
          <Harness enabled={false} />
        </MemoryRouter>
      );
    });
    expect(renderer!.root.findAllByProps({ className: 'hot-route-host' })).toHaveLength(0);
  });
});
