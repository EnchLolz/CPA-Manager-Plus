import {
  memo,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ContextType,
  type ReactNode,
  type RefObject,
} from 'react';
import {
  UNSAFE_LocationContext,
  UNSAFE_RouteContext,
  type Location,
} from 'react-router-dom';
import {
  PAGE_TRANSITION_LAYER_CONTEXT_VALUES,
  PageTransitionLayerContext,
} from '@/components/common/PageTransitionLayer';
import {
  PINNED_HOT_ROUTES,
  RouteActivityContext,
  isHotKeepAliveRoute,
  normalizeHotRoutePath,
} from '@/router/routeActivity';
import './HotRouteHost.scss';

export const DEFAULT_MAX_HOT_ROUTE_SLOTS = 5;

const MOBILE_VIEWPORT_MEDIA_QUERY = '(max-width: 900px)';
const COARSE_POINTER_MEDIA_QUERY = '(pointer: coarse)';

type LocationContextValue = ContextType<typeof UNSAFE_LocationContext>;
type RouteContextValue = ContextType<typeof UNSAFE_RouteContext>;

export interface HotRouteSlotEntry {
  routeKey: string;
  lastUsedOrder: number;
}

interface InternalHotRouteSlot extends HotRouteSlotEntry {
  locationContext: LocationContextValue;
  routeContext: RouteContextValue;
}

export interface HotRouteHostProps {
  /** Enables desktop in-session DOM retention. When false, renders nothing. */
  enabled: boolean;
  /**
   * Connection, credential, and route-base isolation scope. Changing this key
   * synchronously unmounts all retained slots so zero prior-session DOM or state survives.
   */
  resetScope: string;
  /** Normalized route pathname (with routeBase stripped, e.g. `/`, `/accounts`). */
  routePath: string;
  /** Renders the route content for a slot's frozen Location snapshot. */
  renderRoute: (location: Location) => ReactNode;
  /** Shared scroll container used to save and restore per-route scroll offsets. */
  scrollContainerRef?: RefObject<HTMLElement | null>;
  /** Maximum number of concurrently retained hot route slots. */
  maxSlots?: number;
}

// eslint-disable-next-line react-refresh/only-export-components -- viewport helper shared with MainLayout and unit tests
export function isDesktopHotRoutesViewport(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return true;
  }
  try {
    const isNarrow = Boolean(window.matchMedia(MOBILE_VIEWPORT_MEDIA_QUERY)?.matches);
    const isCoarse = Boolean(window.matchMedia(COARSE_POINTER_MEDIA_QUERY)?.matches);
    return !isNarrow && !isCoarse;
  } catch {
    return true;
  }
}

// eslint-disable-next-line react-refresh/only-export-components -- viewport hook shared with MainLayout
export function useDesktopHotRoutesEnabled(): boolean {
  const [enabled, setEnabled] = useState<boolean>(isDesktopHotRoutesViewport);

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }
    let narrowQuery: MediaQueryList | null = null;
    let coarseQuery: MediaQueryList | null = null;
    try {
      narrowQuery = window.matchMedia(MOBILE_VIEWPORT_MEDIA_QUERY);
      coarseQuery = window.matchMedia(COARSE_POINTER_MEDIA_QUERY);
    } catch {
      return;
    }

    const handleChange = () => {
      setEnabled(isDesktopHotRoutesViewport());
    };

    narrowQuery?.addEventListener?.('change', handleChange);
    coarseQuery?.addEventListener?.('change', handleChange);

    return () => {
      narrowQuery?.removeEventListener?.('change', handleChange);
      coarseQuery?.removeEventListener?.('change', handleChange);
    };
  }, []);

  return enabled;
}

/**
 * Pure bounded LRU slot reconciliation that preserves insertion order of
 * surviving slots (preventing DOM node re-insertion) and protects pinned routes
 * (`PINNED_HOT_ROUTES`) plus the currently active route from eviction.
 */
// eslint-disable-next-line react-refresh/only-export-components -- pure LRU helper exported for unit testing
export function reconcileHotRouteSlots<T extends HotRouteSlotEntry = HotRouteSlotEntry>(
  slots: readonly T[],
  activeRouteKey: string | null,
  maxSlots: number,
  nextOrder: number,
  upsertSlot?: (existing: T | undefined, routeKey: string, lastUsedOrder: number) => T
): T[] {
  const capacity = Math.max(1, Math.floor(maxSlots));
  let nextSlots: T[] = [...slots];

  if (activeRouteKey && isHotKeepAliveRoute(activeRouteKey)) {
    const existingIndex = nextSlots.findIndex((slot) => slot.routeKey === activeRouteKey);
    if (existingIndex !== -1) {
      const existing = nextSlots[existingIndex];
      nextSlots[existingIndex] = upsertSlot
        ? upsertSlot(existing, activeRouteKey, nextOrder)
        : ({ ...existing, lastUsedOrder: nextOrder } as T);
    } else {
      const created = upsertSlot
        ? upsertSlot(undefined, activeRouteKey, nextOrder)
        : ({ routeKey: activeRouteKey, lastUsedOrder: nextOrder } as T);
      nextSlots.push(created);
    }
  }

  while (nextSlots.length > capacity) {
    let evictIndex = -1;
    let oldestOrder = Number.POSITIVE_INFINITY;

    for (let index = 0; index < nextSlots.length; index += 1) {
      const slot = nextSlots[index];
      if (slot.routeKey === activeRouteKey || PINNED_HOT_ROUTES.has(slot.routeKey)) {
        continue;
      }
      if (slot.lastUsedOrder < oldestOrder) {
        oldestOrder = slot.lastUsedOrder;
        evictIndex = index;
      }
    }

    if (evictIndex === -1) {
      for (let index = 0; index < nextSlots.length; index += 1) {
        const slot = nextSlots[index];
        if (slot.routeKey === activeRouteKey) {
          continue;
        }
        if (slot.lastUsedOrder < oldestOrder) {
          oldestOrder = slot.lastUsedOrder;
          evictIndex = index;
        }
      }
    }

    if (evictIndex === -1) {
      break;
    }
    nextSlots = nextSlots.filter((_, index) => index !== evictIndex);
  }

  return nextSlots;
}

function applyScrollTop(element: HTMLElement, top: number): void {
  if (element.scrollTop === top) return;
  if (typeof element.scrollTo === 'function') {
    element.scrollTo({ top, left: 0, behavior: 'auto' });
  } else {
    element.scrollTop = top;
  }
}

function supportsContentVisibilityHidden(): boolean {
  return (
    typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('content-visibility', 'hidden')
  );
}

function isSameLocationContext(a: LocationContextValue, b: LocationContextValue): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.navigationType === b.navigationType &&
    a.location.pathname === b.location.pathname &&
    a.location.search === b.location.search &&
    a.location.hash === b.location.hash &&
    a.location.key === b.location.key &&
    a.location.state === b.location.state
  );
}

function isSameRouteContext(a: RouteContextValue, b: RouteContextValue): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  if (a.outlet !== b.outlet || a.isDataRoute !== b.isDataRoute) return false;
  if (a.matches === b.matches) return true;
  if (a.matches.length !== b.matches.length) return false;
  return a.matches.every(
    (match, index) =>
      match.pathname === b.matches[index]?.pathname &&
      match.pathnameBase === b.matches[index]?.pathnameBase &&
      match.route === b.matches[index]?.route
  );
}

interface HotRouteSlotBodyProps {
  isActive: boolean;
  locationContext: LocationContextValue;
  routeContext: RouteContextValue;
  renderRoute: (location: Location) => ReactNode;
}

const HotRouteSlotBody = memo(
  function HotRouteSlotBody({
    locationContext,
    routeContext,
    renderRoute,
  }: HotRouteSlotBodyProps) {
    return (
      <UNSAFE_LocationContext.Provider value={locationContext}>
        <UNSAFE_RouteContext.Provider value={routeContext}>
          {renderRoute(locationContext.location)}
        </UNSAFE_RouteContext.Provider>
      </UNSAFE_LocationContext.Provider>
    );
  },
  (prev, next) => {
    // Parked slots stay frozen on their last active router snapshot and perform
    // zero body re-renders while other routes navigate or parent closures refresh.
    if (!next.isActive) {
      return true;
    }
    return (
      prev.isActive === next.isActive &&
      prev.locationContext === next.locationContext &&
      prev.routeContext === next.routeContext &&
      prev.renderRoute === next.renderRoute
    );
  }
);

interface HotRouteSlotState {
  slots: InternalHotRouteSlot[];
  order: number;
}

function HotRouteHostInner({
  routePath,
  renderRoute,
  scrollContainerRef,
  maxSlots = DEFAULT_MAX_HOT_ROUTE_SLOTS,
}: Omit<HotRouteHostProps, 'enabled' | 'resetScope'>) {
  const liveLocationContext = useContext(UNSAFE_LocationContext);
  const liveRouteContext = useContext(UNSAFE_RouteContext);
  const normalizedRoute = normalizeHotRoutePath(routePath);
  const activeRouteKey = isHotKeepAliveRoute(normalizedRoute) ? normalizedRoute : null;
  const resolvedMaxSlots = Math.max(1, Math.floor(maxSlots));

  const [slotState, setSlotState] = useState<HotRouteSlotState>(() => {
    if (!activeRouteKey) {
      return { slots: [], order: 0 };
    }
    return {
      slots: [
        {
          routeKey: activeRouteKey,
          lastUsedOrder: 1,
          locationContext: liveLocationContext,
          routeContext: liveRouteContext,
        },
      ],
      order: 1,
    };
  });

  const existingActiveSlot = activeRouteKey
    ? slotState.slots.find((slot) => slot.routeKey === activeRouteKey)
    : undefined;
  const needsSlotReconcile = activeRouteKey
    ? !existingActiveSlot ||
      existingActiveSlot.lastUsedOrder !== slotState.order ||
      !isSameLocationContext(existingActiveSlot.locationContext, liveLocationContext) ||
      !isSameRouteContext(existingActiveSlot.routeContext, liveRouteContext) ||
      slotState.slots.length > resolvedMaxSlots
    : slotState.slots.length > resolvedMaxSlots;

  if (needsSlotReconcile) {
    const nextOrder = activeRouteKey ? slotState.order + 1 : slotState.order;
    const nextSlots = reconcileHotRouteSlots<InternalHotRouteSlot>(
      slotState.slots,
      activeRouteKey,
      resolvedMaxSlots,
      nextOrder,
      (existing, key, order) => ({
        routeKey: key,
        lastUsedOrder: order,
        locationContext:
          existing && isSameLocationContext(existing.locationContext, liveLocationContext)
            ? existing.locationContext
            : liveLocationContext,
        routeContext:
          existing && isSameRouteContext(existing.routeContext, liveRouteContext)
            ? existing.routeContext
            : liveRouteContext,
      })
    );
    setSlotState({ slots: nextSlots, order: nextOrder });
  }

  const scrollPositionsRef = useRef<Map<string, number>>(new Map());

  useEffect(() => {
    const retainedKeys = new Set(slotState.slots.map((slot) => slot.routeKey));
    for (const savedKey of scrollPositionsRef.current.keys()) {
      if (!retainedKeys.has(savedKey)) {
        scrollPositionsRef.current.delete(savedKey);
      }
    }
  }, [slotState.slots]);

  useLayoutEffect(() => {
    const container = scrollContainerRef?.current ?? null;
    const scrollPositions = scrollPositionsRef.current;
    if (activeRouteKey && container) {
      const savedTop = scrollPositions.get(activeRouteKey) ?? 0;
      applyScrollTop(container, savedTop);
    }

    return () => {
      if (!activeRouteKey || !container) return;
      scrollPositions.set(activeRouteKey, container.scrollTop);
    };
  }, [activeRouteKey, scrollContainerRef]);

  if (slotState.slots.length === 0) {
    return null;
  }

  // Only set `inert` when `content-visibility: hidden` is unsupported; modern
  // engines already exclude hidden content-visibility subtrees from focus and
  // hit-testing without invalidating style across large parked trees.
  const useInertFallback = !supportsContentVisibilityHidden();

  return (
    <div className="hot-route-host">
      {slotState.slots.map((slot) => {
        const isActive = slot.routeKey === activeRouteKey;
        const layerContextValue = isActive
          ? PAGE_TRANSITION_LAYER_CONTEXT_VALUES.current
          : PAGE_TRANSITION_LAYER_CONTEXT_VALUES.stacked;
        return (
          <div
            key={slot.routeKey}
            className={
              isActive ? 'hot-route-slot' : 'hot-route-slot hot-route-slot--inactive'
            }
            data-hot-route={slot.routeKey}
            data-hot-route-active={isActive ? 'true' : 'false'}
            aria-hidden={!isActive}
            inert={!isActive && useInertFallback ? true : undefined}
          >
            <RouteActivityContext.Provider value={isActive}>
              <PageTransitionLayerContext.Provider value={layerContextValue}>
                <HotRouteSlotBody
                  isActive={isActive}
                  locationContext={slot.locationContext}
                  routeContext={slot.routeContext}
                  renderRoute={renderRoute}
                />
              </PageTransitionLayerContext.Provider>
            </RouteActivityContext.Provider>
          </div>
        );
      })}
    </div>
  );
}

export function HotRouteHost(props: HotRouteHostProps) {
  if (!props.enabled) {
    return null;
  }
  return (
    <HotRouteHostInner
      key={props.resetScope}
      routePath={props.routePath}
      renderRoute={props.renderRoute}
      scrollContainerRef={props.scrollContainerRef}
      maxSlots={props.maxSlots}
    />
  );
}
