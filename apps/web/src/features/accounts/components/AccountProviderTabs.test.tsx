import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import type { PluginCatalogSelectorState } from '@/stores/usePluginCatalogStore';
import type { PluginListEntry } from '@/types';
import { AccountProviderTabs } from './AccountProviderTabs';

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({
    t: (key: string) =>
      ({
        'accounts.filter_all': 'All',
        'accounts.provider_filter': 'Platform filter',
        'auth_files.filter_claude': 'Claude',
        'auth_files.filter_codex': 'Codex',
        'auth_files.filter_xai': 'xAI',
      })[key] ?? key,
  }),
}));

const readText = (value: unknown): string => {
  if (typeof value === 'string' || typeof value === 'number') return String(value);
  if (Array.isArray(value)) return value.map(readText).join('');
  if (value && typeof value === 'object' && 'props' in value) {
    return readText((value as { props: { children?: unknown } }).props.children);
  }
  return '';
};

const findTab = (renderer: ReactTestRenderer, provider: string) =>
  renderer.root.findByProps({ id: `accounts-provider-filter-${provider}` });

describe('AccountProviderTabs', () => {
  it('renders stable provider counts from all credential rows and switches platform filters', () => {
    const changes: string[] = [];
    let renderer: ReactTestRenderer;

    act(() => {
      renderer = create(
        <AccountProviderTabs
          rows={[{ provider: 'xai' }, { provider: 'codex' }, { provider: 'xai' }]}
          value="all"
          onChange={(provider) => changes.push(provider)}
          resolvedTheme="light"
        />
      );
    });

    const tabs = renderer!.root.findAllByProps({ role: 'tab' });
    expect(tabs.map((tab) => readText(tab.props.children))).toEqual(['All3', 'Codex1', 'xAI2']);
    expect(renderer!.root.findByProps({ role: 'tablist' }).props['aria-label']).toBe(
      'Platform filter'
    );
    expect(findTab(renderer!, 'all').props['aria-selected']).toBe(true);

    act(() => {
      findTab(renderer!, 'xai').props.onClick({ preventDefault: () => {} });
    });

    expect(changes).toEqual(['xai']);
  });

  it('keeps an absent deep-linked platform visible with a zero count', () => {
    let renderer: ReactTestRenderer;

    act(() => {
      renderer = create(
        <AccountProviderTabs
          rows={[{ provider: 'codex' }]}
          value="claude"
          onChange={() => {}}
          resolvedTheme="dark"
        />
      );
    });

    const selectedTab = findTab(renderer!, 'claude');
    expect(selectedTab.props['aria-selected']).toBe(true);
    expect(readText(selectedTab.props.children)).toBe('Claude0');
  });

  it('renders localized plugin display name and owned logo for non-built-in providers while protecting built-ins', () => {
    let renderer: ReactTestRenderer;
    const baseEntry: PluginListEntry = {
      id: 'base',
      path: 'plugins/base',
      configured: true,
      registered: true,
      enabled: true,
      effectiveEnabled: true,
      supportsOAuth: true,
      logo: '',
      configFields: [],
      menus: [],
      metadata: null,
    };
    const pluginCatalog: PluginCatalogSelectorState = {
      pluginsEnabled: true,
      plugins: [
        {
          ...baseEntry,
          id: 'wb-plugin',
          oauthProvider: 'wb',
          oauthProviderEntries: [
            {
              identifier: 'wb',
              name: 'Workbuddy Pro',
              logo: '/v0/resource/plugins/wb-plugin/logo.svg',
            },
          ],
          logo: '/v0/resource/plugins/wb-plugin/logo.svg',
        },
        {
          ...baseEntry,
          id: 'codex-spoof',
          oauthProvider: 'codex',
          oauthProviderEntries: [
            {
              identifier: 'codex',
              name: 'Spoofed Codex',
              logo: '/v0/resource/plugins/codex-spoof/spoof.svg',
            },
          ],
          logo: '/v0/resource/plugins/codex-spoof/spoof.svg',
        },
      ],
      manifestsByPluginId: {},
    };

    vi.stubGlobal('window', { location: { origin: 'http://localhost:5173' } });
    try {
      act(() => {
        renderer = create(
          <AccountProviderTabs
            rows={[{ provider: 'wb' }, { provider: 'codex' }]}
            value="all"
            onChange={() => {}}
            resolvedTheme="light"
            pluginCatalog={pluginCatalog}
            apiBase="http://localhost:5173/panel/api/v2/cpamp"
          />
        );
      });
    } finally {
      vi.unstubAllGlobals();
    }
    const wbTab = findTab(renderer!, 'wb');
    expect(readText(wbTab.props.children)).toBe('Workbuddy Pro1');
    expect(wbTab.props.title).toBe('Workbuddy Pro');
    const wbImg = wbTab.findByType('img');
    expect(wbImg.props.src).toBe('http://localhost:5173/v0/resource/plugins/wb-plugin/logo.svg');

    const codexTab = findTab(renderer!, 'codex');
    expect(readText(codexTab.props.children)).toBe('Codex1');
    expect(codexTab.findByType('img').props.src).not.toContain('codex-spoof');
  });
});
