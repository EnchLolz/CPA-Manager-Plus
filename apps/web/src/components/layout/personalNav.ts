/**
 * Personal fork: two pages to look at, and everything agents manage behind one
 * section. Works on upstream's finished model, so new upstream pages show up under
 * Manage without touching the registry.
 */
import type { ReactNode } from 'react';
import type { CanonicalNavModel, NavItem } from './navRegistry';

export interface PersonalNavModel extends Omit<CanonicalNavModel, 'dashboardItem'> {
  /** Always visible, outside every section. */
  topItems: NavItem[];
}

export const personalizeNav = (
  model: CanonicalNavModel,
  icons: { overview: ReactNode; usage: ReactNode; manage: ReactNode }
): PersonalNavModel => {
  const topItems: NavItem[] = [
    { id: 'overview', path: '/', label: 'Overview', icon: icons.overview, pinnable: false },
    {
      id: 'usage',
      path: '/usage',
      label: 'Usage',
      icon: icons.usage,
      exact: true,
      pinnable: false,
    },
  ];
  const canonicalSections = [
    {
      id: 'manage',
      label: 'Manage',
      icon: icons.manage,
      items: [
        // Upstream's home page, which Overview replaced at "/".
        { ...model.dashboardItem, path: '/dashboard', pinnable: true },
        ...model.canonicalSections.flatMap((section) => section.items),
      ],
    },
  ];
  const canonicalItems = [...topItems, ...canonicalSections[0].items];
  return {
    topItems,
    canonicalSections,
    canonicalItems,
    canonicalNavOrder: canonicalItems.map((item) => item.path),
  };
};
