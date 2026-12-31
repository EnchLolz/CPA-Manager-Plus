import { createContext, useContext } from 'react';

/**
 * Non-sensitive desktop routes eligible for in-session DOM retention via
 * `content-visibility: hidden` inside `HotRouteHost`.
 *
 * Secret-bearing or form-heavy workspaces (`/api-keys`, `/config`, `/gateway`,
 * `/system`, `/oauth`, `/ai-providers`, `/plugins`, `/logs`) stay outside this
 * set so drafts, modals, and viewport-locked layouts keep their dedicated
 * lifecycle.
 */
export const HOT_KEEP_ALIVE_ROUTES: ReadonlySet<string> = new Set([
  '/',
  '/usage',
  '/dashboard',
  '/accounts',
  '/monitoring',
  '/usage-analytics',
  '/model-prices',
  '/system/runtime',
  '/usage-maintenance',
]);

export const PINNED_HOT_ROUTES: ReadonlySet<string> = new Set(['/']);

export function normalizeHotRoutePath(pathname: string): string {
  // Personal fork: "/" is Overview, so "/dashboard" is a page of its own.
  return pathname.replace(/\/+$/, '') || '/';
}

export function isHotKeepAliveRoute(pathname: string): boolean {
  return HOT_KEEP_ALIVE_ROUTES.has(normalizeHotRoutePath(pathname));
}

/**
 * Indicates whether the enclosing route subtree is currently active (`true`)
 * or parked off-screen inside `HotRouteHost` (`false`).
 *
 * Defaults to `true` so routes rendered outside `HotRouteHost` (and standalone
 * unit tests) behave identically without requiring a provider.
 */
export const RouteActivityContext = createContext<boolean>(true);

export function useIsRouteActive(): boolean {
  return useContext(RouteActivityContext);
}
