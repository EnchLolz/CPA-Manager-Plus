import { describe, expect, it } from 'vitest';
import type { TFunction } from 'i18next';
import { buildCanonicalNavModel, type NavSidebarIconSet } from './navRegistry';
import { personalizeNav } from './personalNav';
import { isHotKeepAliveRoute, normalizeHotRoutePath } from '@/router/routeActivity';

const model = () =>
  buildCanonicalNavModel({
    t: ((key: string) => key) as unknown as TFunction,
    icons: {} as NavSidebarIconSet,
    featureAvailability: {
      requestMonitoringAvailable: true,
      modelPricesAvailable: true,
      managerServiceAvailable: true,
    },
    hasHostRoutes: false,
    pluginControlMenuVisible: true,
    pluginResources: [],
    apiBase: '',
    renderPluginIcon: () => null,
  });

describe('personalizeNav', () => {
  it('shows Overview and Usage and keeps every upstream page under Manage', () => {
    const upstream = model();
    const personal = personalizeNav(upstream, { overview: null, usage: null, manage: null });
    expect(personal.topItems.map((item) => item.path)).toEqual(['/', '/usage']);
    expect(personal.canonicalSections.map((section) => section.label)).toEqual(['Manage']);
    expect(personal.canonicalSections[0].items.map((item) => item.path)).toEqual([
      '/dashboard',
      ...upstream.canonicalSections.flatMap((section) => section.items.map((item) => item.path)),
    ]);
    expect(new Set(personal.canonicalNavOrder).size).toBe(personal.canonicalNavOrder.length);
  });

  it('treats Overview and the dashboard as two pages', () => {
    expect(normalizeHotRoutePath('/dashboard/')).toBe('/dashboard');
    expect(['/', '/usage', '/dashboard'].every(isHotKeepAliveRoute)).toBe(true);
  });
});
