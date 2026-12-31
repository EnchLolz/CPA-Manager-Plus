import {
  ReactNode,
  SVGProps,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';
import { NavLink, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { HeaderMenu } from './HeaderMenu';
import { PageTransition } from '@/components/common/PageTransition';
import { DatabaseMaintenanceBanner } from '@/components/common/DatabaseMaintenanceBanner';
import { DatabaseMaintenanceProvider } from '@/components/common/DatabaseMaintenanceContext';
import { MainRoutes } from '@/router/MainRoutes';
import {
  IconChevronDown,
  IconSidebarAuthFiles,
  IconSidebarConfig,
  IconSidebarDashboard,
  IconSidebarQuota,
  IconSidebarLogs,
  IconSidebarMonitor,
  IconSidebarOauth,
  IconSidebarPlugins,
  IconSidebarProviders,
  IconSidebarSystem,
  IconSidebarUsage,
  IconSlidersHorizontal,
} from '@/components/ui/icons';
import {
  CPAMP_SYMBOL_COLOR_PNG_URL,
  CPAMP_WORDMARK_COLOR_PNG_URL,
  CPAMP_WORDMARK_ON_DARK_PNG_URL,
} from '@/assets/brand';
import { useAuthStore, useConfigStore, useNotificationStore } from '@/stores';
import { pluginsApi } from '@/services/api';
import {
  collectPluginResourceEntries,
  isPluginManagementNavVisible,
  isPluginResourceNavVisible,
  PLUGIN_RESOURCES_REFRESH_EVENT,
  resolvePluginAssetURL,
  type PluginResourceEntry,
} from '@/features/plugins/pluginResources';
import { triggerHeaderRefresh } from '@/hooks/useHeaderRefresh';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import { getDemoLogoutPath, prefixRouteBase, stripRouteBase } from '@/features/demo/demoMode';
import { STORAGE_KEY_SIDEBAR } from '@/utils/constants';

const SIDEBAR_ICON_SIZE = 20;
const STORAGE_KEY_MANAGE_OPEN = 'personal.nav.manageOpen';

const sidebarIcons: Record<string, ReactNode> = {
  overview: <IconSidebarQuota size={SIDEBAR_ICON_SIZE} />,
  usage: <IconSidebarUsage size={SIDEBAR_ICON_SIZE} />,
  manage: <IconSlidersHorizontal size={SIDEBAR_ICON_SIZE} />,
  dashboard: <IconSidebarDashboard size={SIDEBAR_ICON_SIZE} />,
  aiProviders: <IconSidebarProviders size={SIDEBAR_ICON_SIZE} />,
  authFiles: <IconSidebarAuthFiles size={SIDEBAR_ICON_SIZE} />,
  oauth: <IconSidebarOauth size={SIDEBAR_ICON_SIZE} />,
  usageAnalytics: <IconSidebarUsage size={SIDEBAR_ICON_SIZE} />,
  monitoring: <IconSidebarMonitor size={SIDEBAR_ICON_SIZE} />,
  plugins: <IconSidebarPlugins size={SIDEBAR_ICON_SIZE} />,
  config: <IconSidebarConfig size={SIDEBAR_ICON_SIZE} />,
  logs: <IconSidebarLogs size={SIDEBAR_ICON_SIZE} />,
  system: <IconSidebarSystem size={SIDEBAR_ICON_SIZE} />,
};

// Header action icons - smaller size for header buttons
const headerIconProps: SVGProps<SVGSVGElement> = {
  width: 16,
  height: 16,
  viewBox: '0 0 24 24',
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 2,
  strokeLinecap: 'round',
  strokeLinejoin: 'round',
  'aria-hidden': 'true',
  focusable: 'false',
};

const headerIcons = {
  refresh: (
    <svg {...headerIconProps}>
      <path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" />
      <path d="M21 3v5h-5" />
    </svg>
  ),
  menu: (
    <svg {...headerIconProps}>
      <path d="M4 7h16" />
      <path d="M4 12h16" />
      <path d="M4 17h16" />
    </svg>
  ),
  close: (
    <svg {...headerIconProps}>
      <path d="M18 6 6 18" />
      <path d="m6 6 12 12" />
    </svg>
  ),
  sidebarCollapse: (
    <svg {...headerIconProps}>
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <path d="M9 4v16" />
      <path d="m16 9-3 3 3 3" />
    </svg>
  ),
  sidebarExpand: (
    <svg {...headerIconProps}>
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <path d="M9 4v16" />
      <path d="m13 9 3 3-3 3" />
    </svg>
  ),
};

function PluginSidebarIcon({ src }: { src: string }) {
  const [failed, setFailed] = useState(false);
  const showImage = Boolean(src) && !failed;

  return showImage ? (
    <img src={src} alt="" onError={() => setFailed(true)} />
  ) : (
    <IconSidebarPlugins size={SIDEBAR_ICON_SIZE} />
  );
}

type NavItem = {
  path: string;
  label: string;
  shortLabel?: string;
  icon: ReactNode;
  exact?: boolean;
};

interface MainLayoutProps {
  routeBase?: string;
  demoMode?: boolean;
}

function MainLayoutContent({ routeBase = '', demoMode = false }: MainLayoutProps = {}) {
  const { t } = useTranslation();
  const { showNotification } = useNotificationStore();
  const location = useLocation();
  const navigate = useNavigate();
  const routePathname = stripRouteBase(location.pathname, routeBase);

  const logout = useAuthStore((state) => state.logout);
  const connectionStatus = useAuthStore((state) => state.connectionStatus);
  const apiBase = useAuthStore((state) => state.apiBase);
  const supportsPlugin = useAuthStore((state) => state.supportsPlugin);

  const config = useConfigStore((state) => state.config);
  const fetchConfig = useConfigStore((state) => state.fetchConfig);
  const clearCache = useConfigStore((state) => state.clearCache);
  const featureAvailability = usePanelFeatureAvailability();

  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => {
    try {
      return localStorage.getItem(STORAGE_KEY_SIDEBAR) === 'true';
    } catch {
      return false;
    }
  });
  const [manageOpen, setManageOpen] = useState(() => {
    try {
      return localStorage.getItem(STORAGE_KEY_MANAGE_OPEN) === 'true';
    } catch {
      return false;
    }
  });
  const [pluginResources, setPluginResources] = useState<PluginResourceEntry[]>([]);
  const contentRef = useRef<HTMLDivElement | null>(null);
  const headerRef = useRef<HTMLElement | null>(null);

  const fullBrandName = 'CPA Manager Plus';
  const isLogsPage = routePathname.startsWith('/logs');
  const isPluginResourcePage = routePathname.startsWith('/plugin-pages');
  const showSidebarLabels = !sidebarCollapsed || sidebarOpen;
  const configPluginsEnabled = config?.pluginsEnabled;
  const pluginControlMenuVisible = isPluginManagementNavVisible({
    supportsPlugin,
    pluginsEnabled: configPluginsEnabled,
  });

  // 将顶部悬浮控制区高度写入 CSS 变量，供移动端粘性元素和浮层避让。
  useLayoutEffect(() => {
    const updateHeaderHeight = () => {
      const height = headerRef.current?.offsetHeight;
      if (height) {
        document.documentElement.style.setProperty('--header-height', `${height}px`);
      }
    };

    updateHeaderHeight();

    const resizeObserver =
      typeof ResizeObserver !== 'undefined' && headerRef.current
        ? new ResizeObserver(updateHeaderHeight)
        : null;
    if (resizeObserver && headerRef.current) {
      resizeObserver.observe(headerRef.current);
    }

    window.addEventListener('resize', updateHeaderHeight);

    return () => {
      if (resizeObserver) {
        resizeObserver.disconnect();
      }
      window.removeEventListener('resize', updateHeaderHeight);
    };
  }, []);

  // 将主内容区的中心点写入 CSS 变量，供底部浮层（配置面板操作栏、提供商导航）对齐到内容区
  useLayoutEffect(() => {
    const updateContentCenter = () => {
      const el = contentRef.current;
      if (!el) return;
      const rect = el.getBoundingClientRect();
      const centerX = rect.left + rect.width / 2;
      document.documentElement.style.setProperty('--content-center-x', `${centerX}px`);
    };

    updateContentCenter();

    const resizeObserver =
      typeof ResizeObserver !== 'undefined' && contentRef.current
        ? new ResizeObserver(updateContentCenter)
        : null;

    if (resizeObserver && contentRef.current) {
      resizeObserver.observe(contentRef.current);
    }

    window.addEventListener('resize', updateContentCenter);

    return () => {
      if (resizeObserver) {
        resizeObserver.disconnect();
      }
      window.removeEventListener('resize', updateContentCenter);
      document.documentElement.style.removeProperty('--content-center-x');
    };
  }, []);

  useEffect(() => {
    fetchConfig().catch(() => {
      // ignore initial failure; login flow会提示
    });
  }, [fetchConfig]);

  const loadPluginResources = useCallback(async () => {
    if (connectionStatus !== 'connected' || !supportsPlugin) {
      setPluginResources([]);
      return;
    }

    try {
      const plugins = await pluginsApi.list();
      setPluginResources(
        isPluginResourceNavVisible({
          supportsPlugin,
          pluginsEnabled: plugins.pluginsEnabled,
        })
          ? collectPluginResourceEntries(plugins.plugins)
          : []
      );
    } catch {
      setPluginResources([]);
    }
  }, [connectionStatus, supportsPlugin]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void loadPluginResources();
    }, 0);

    window.addEventListener(PLUGIN_RESOURCES_REFRESH_EVENT, loadPluginResources);

    return () => {
      window.clearTimeout(timer);
      window.removeEventListener(PLUGIN_RESOURCES_REFRESH_EVENT, loadPluginResources);
    };
  }, [apiBase, configPluginsEnabled, loadPluginResources]);

  const navShortLabel = (key: string, fallback: string) => {
    const shortKey = `${key}_short`;
    const label = t(shortKey, { defaultValue: fallback });
    return label === shortKey ? fallback : label;
  };
  const overviewNavItem: NavItem = {
    path: '/',
    label: 'Overview',
    shortLabel: 'Overview',
    icon: sidebarIcons.overview,
    exact: true,
  };
  const usageNavItem: NavItem = {
    path: '/usage',
    label: 'Usage',
    shortLabel: 'Usage',
    icon: sidebarIcons.usage,
  };
  const dashboardNavItem: NavItem = {
    path: '/dashboard',
    label: t('nav.dashboard'),
    shortLabel: navShortLabel('nav.dashboard', t('nav.dashboard')),
    icon: sidebarIcons.dashboard,
  };
  const usageAnalyticsNavItem = featureAvailability.requestMonitoringAvailable
    ? {
        path: '/usage-analytics',
        label: t('nav.usage_analytics'),
        shortLabel: navShortLabel('nav.usage_analytics', t('nav.usage_analytics')),
        icon: sidebarIcons.usageAnalytics,
      }
    : null;
  const monitoringNavItem = featureAvailability.requestMonitoringAvailable
    ? {
        path: '/monitoring',
        label: t('nav.monitoring_center'),
        shortLabel: navShortLabel('nav.monitoring_center', t('nav.monitoring_center')),
        icon: sidebarIcons.monitoring,
      }
    : null;
  const usageMaintenanceNavItem: NavItem | null =
    featureAvailability.panelHostMode === 'manager_embedded' &&
    featureAvailability.managerServiceAvailable
      ? {
          path: '/usage-maintenance',
          label: t('nav.usage_maintenance', { defaultValue: 'Usage Maintenance' }),
          shortLabel: navShortLabel(
            'nav.usage_maintenance',
            t('nav.usage_maintenance', { defaultValue: 'Maintenance' })
          ),
          icon: sidebarIcons.system,
        }
      : null;
  const operationNavItems: NavItem[] = [
    {
      path: '/logs',
      label: t('nav.logs'),
      shortLabel: navShortLabel('nav.logs', t('nav.logs')),
      icon: sidebarIcons.logs,
    },
  ];
  const pluginControlNavItems: NavItem[] = pluginControlMenuVisible
    ? [
        {
          path: '/plugins',
          label: t('nav.plugins'),
          shortLabel: navShortLabel('nav.plugins', t('nav.plugins')),
          icon: sidebarIcons.plugins,
        },
      ]
    : [];
  const pluginResourceNavItems: NavItem[] = pluginControlMenuVisible
    ? pluginResources.map((resource) => ({
        path: resource.route,
        label: resource.label,
        shortLabel: resource.label,
        icon: <PluginSidebarIcon src={resolvePluginAssetURL(resource.pluginLogo, apiBase)} />,
      }))
    : [];
  // Personal fork: two pages to look at, and everything agents manage behind one row.
  const primaryNavItems: NavItem[] = [overviewNavItem, usageNavItem];
  const manageNavSections: NavItem[][] = [
    [
      dashboardNavItem,
      ...(usageAnalyticsNavItem ? [usageAnalyticsNavItem] : []),
      ...(monitoringNavItem ? [monitoringNavItem] : []),
      ...(usageMaintenanceNavItem ? [usageMaintenanceNavItem] : []),
    ],
    [
      {
        path: '/config',
        label: t('nav.config_management'),
        shortLabel: navShortLabel('nav.config_management', t('nav.config_management')),
        icon: sidebarIcons.config,
      },
      {
        path: '/ai-providers',
        label: t('nav.ai_providers'),
        shortLabel: navShortLabel('nav.ai_providers', t('nav.ai_providers')),
        icon: sidebarIcons.aiProviders,
      },
      ...pluginControlNavItems,
    ],
    [
      {
        path: '/accounts',
        label: t('nav.accounts', { defaultValue: t('accounts.title') }),
        shortLabel: navShortLabel(
          'nav.accounts',
          t('nav.accounts', { defaultValue: t('accounts.title') })
        ),
        icon: sidebarIcons.authFiles,
      },
      {
        path: '/oauth',
        label: t('nav.oauth', { defaultValue: 'OAuth' }),
        shortLabel: navShortLabel('nav.oauth', t('nav.oauth', { defaultValue: 'OAuth' })),
        icon: sidebarIcons.oauth,
      },
    ],
    operationNavItems,
    pluginResourceNavItems,
    [
      {
        path: '/system',
        label: t('nav.system_info'),
        shortLabel: navShortLabel('nav.system_info', t('nav.system_info')),
        icon: sidebarIcons.system,
      },
    ],
  ].filter((section) => section.length > 0);
  const navItems = [...primaryNavItems, ...manageNavSections.flat()];
  const navOrder = navItems.map((item) => item.path);
  const getRouteOrder = (pathname: string) => {
    const trimmedPath =
      pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname;
    const normalizedPath = trimmedPath;

    const aiProvidersIndex = navOrder.indexOf('/ai-providers');
    if (aiProvidersIndex !== -1) {
      if (normalizedPath === '/ai-providers') return aiProvidersIndex;
      if (normalizedPath.startsWith('/ai-providers/')) {
        if (normalizedPath.startsWith('/ai-providers/gemini')) return aiProvidersIndex + 0.1;
        if (normalizedPath.startsWith('/ai-providers/codex')) return aiProvidersIndex + 0.2;
        if (normalizedPath.startsWith('/ai-providers/claude')) return aiProvidersIndex + 0.3;
        if (normalizedPath.startsWith('/ai-providers/vertex')) return aiProvidersIndex + 0.4;
        if (normalizedPath.startsWith('/ai-providers/openai')) return aiProvidersIndex + 0.6;
        return aiProvidersIndex + 0.05;
      }
    }

    const exactIndex = navOrder.indexOf(normalizedPath);
    if (exactIndex !== -1) return exactIndex;
    const nestedIndex = navOrder.findIndex(
      (path) => path !== '/' && normalizedPath.startsWith(`${path}/`)
    );
    return nestedIndex === -1 ? null : nestedIndex;
  };

  const getTransitionVariant = useCallback((fromPathname: string, toPathname: string) => {
    const normalize = (pathname: string) => {
      const trimmed =
        pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname;
      return trimmed;
    };

    const from = normalize(fromPathname);
    const to = normalize(toPathname);
    const isAccounts = (pathname: string) => pathname === '/accounts';
    const isAiProviders = (pathname: string) =>
      pathname === '/ai-providers' || pathname.startsWith('/ai-providers/');
    if (isAccounts(from) && isAccounts(to)) return 'ios';
    if (isAiProviders(from) && isAiProviders(to)) return 'ios';
    return 'none';
  }, []);

  const handleRefreshAll = async () => {
    clearCache();
    const results = await Promise.allSettled([
      fetchConfig(undefined, true),
      loadPluginResources(),
      triggerHeaderRefresh(),
    ]);
    const rejected = results.find((result) => result.status === 'rejected');
    if (rejected && rejected.status === 'rejected') {
      const reason = rejected.reason;
      const message =
        typeof reason === 'string' ? reason : reason instanceof Error ? reason.message : '';
      showNotification(
        `${t('notification.refresh_failed')}${message ? `: ${message}` : ''}`,
        'error'
      );
      return;
    }
    showNotification(t('notification.data_refreshed'), 'success');
  };
  const handleLogout = () => {
    if (demoMode) {
      navigate(getDemoLogoutPath(routeBase), { replace: true });
      return;
    }
    logout();
  };
  const mobileSidebarToggleLabel = sidebarOpen
    ? t('sidebar.toggle_collapse', { defaultValue: 'Close navigation' })
    : t('sidebar.toggle_expand', { defaultValue: 'Open navigation' });
  const normalizedLocationPath =
    routePathname.length > 1 && routePathname.endsWith('/')
      ? routePathname.slice(0, -1)
      : routePathname;
  const currentPath = normalizedLocationPath;
  const matchesNavPath = (item: NavItem, pathname: string) =>
    item.path === '/' || item.exact
      ? pathname === item.path
      : pathname === item.path || pathname.startsWith(`${item.path}/`);
  const activeNavItem =
    [...navItems]
      .sort((a, b) => b.path.length - a.path.length)
      .find((item) => matchesNavPath(item, currentPath)) ?? null;
  const manageActive = activeNavItem !== null && !primaryNavItems.includes(activeNavItem);
  const toggleManage = () => {
    const next = !manageOpen;
    setManageOpen(next);
    try {
      localStorage.setItem(STORAGE_KEY_MANAGE_OPEN, String(next));
    } catch {
      /* ignore storage failures */
    }
  };
  const renderNavItem = (item: NavItem) => (
    <NavLink
      key={item.path}
      to={prefixRouteBase(item.path, routeBase)}
      end={item.path === '/' || item.exact}
      className={({ isActive }) =>
        `nav-item ${isActive || matchesNavPath(item, currentPath) ? 'active' : ''}`
      }
      onClick={() => setSidebarOpen(false)}
      title={item.label}
    >
      <span className="nav-icon">{item.icon}</span>
      {showSidebarLabels && <span className="nav-label">{item.label}</span>}
    </NavLink>
  );
  const standaloneRouteLabel =
    currentPath === '/accounts' ? t('nav.accounts', { defaultValue: t('accounts.title') }) : null;
  const currentRouteLabel = activeNavItem?.label ?? standaloneRouteLabel ?? fullBrandName;

  return (
    <div
      className={[
        'app-shell',
        sidebarCollapsed ? 'sidebar-is-collapsed' : '',
        isPluginResourcePage ? 'plugin-resource-shell' : '',
      ]
        .filter(Boolean)
        .join(' ')}
    >
      <header className="main-header" ref={headerRef}>
        <div className="navbar">
          <div className="navbar-left">
            <button
              type="button"
              className="hamburger-container"
              onClick={() => {
                if (window.matchMedia('(max-width: 768px)').matches) {
                  setSidebarOpen((prev) => !prev);
                  return;
                }
                setSidebarCollapsed((prev) => {
                  const next = !prev;
                  try {
                    localStorage.setItem(STORAGE_KEY_SIDEBAR, String(next));
                  } catch {
                    /* ignore storage failures */
                  }
                  return next;
                });
              }}
              title={mobileSidebarToggleLabel}
              aria-label={mobileSidebarToggleLabel}
            >
              {sidebarOpen
                ? headerIcons.close
                : sidebarCollapsed
                  ? headerIcons.sidebarExpand
                  : headerIcons.sidebarCollapse}
            </button>

            <nav
              className="app-breadcrumb"
              aria-label={t('common.navigation', { defaultValue: 'Navigation' })}
            >
              <span className="breadcrumb-item">{currentRouteLabel}</span>
            </nav>
          </div>

          <div className="navbar-right">
            <Button
              variant="ghost"
              size="sm"
              onClick={handleRefreshAll}
              title={t('header.refresh_all')}
              aria-label={t('header.refresh_all')}
            >
              {headerIcons.refresh}
            </Button>

            <HeaderMenu onLogout={handleLogout} />
          </div>
        </div>
      </header>

      <div className="main-body">
        <button
          type="button"
          className={`sidebar-backdrop ${sidebarOpen ? 'visible' : ''}`}
          onClick={() => setSidebarOpen(false)}
          aria-label={t('common.close')}
          aria-hidden={!sidebarOpen}
          tabIndex={sidebarOpen ? 0 : -1}
        />

        <aside
          className={`sidebar ${sidebarOpen ? 'open' : ''} ${sidebarCollapsed ? 'collapsed' : ''}`}
        >
          <div className="sidebar-brand" title={fullBrandName}>
            <div className="sidebar-brand-main">
              <img
                src={CPAMP_SYMBOL_COLOR_PNG_URL}
                alt={showSidebarLabels ? '' : 'CPA Manager Plus'}
                className="sidebar-brand-symbol"
              />
              {showSidebarLabels && (
                <>
                  <img
                    src={CPAMP_WORDMARK_COLOR_PNG_URL}
                    alt="CPA Manager Plus"
                    className="sidebar-brand-wordmark sidebar-brand-wordmark-light"
                  />
                  <img
                    src={CPAMP_WORDMARK_ON_DARK_PNG_URL}
                    alt="CPA Manager Plus"
                    className="sidebar-brand-wordmark sidebar-brand-wordmark-dark"
                  />
                </>
              )}
            </div>
          </div>

          <div className="nav-section">
            <div className="nav-menu-section">{primaryNavItems.map(renderNavItem)}</div>
            <div className="nav-menu-divider" aria-hidden="true" />
            <button
              type="button"
              className={`nav-item nav-manage ${manageActive && !manageOpen ? 'active' : ''}`}
              onClick={toggleManage}
              aria-expanded={manageOpen}
              title="Manage"
            >
              <span className="nav-icon">{sidebarIcons.manage}</span>
              {showSidebarLabels && <span className="nav-label">Manage</span>}
              <IconChevronDown size={14} />
            </button>
            {manageOpen && (
              <div className="nav-manage-items">
                {manageNavSections.map((section, sectionIndex) => (
                  <div className="nav-menu-section" key={`nav-section-${sectionIndex}`}>
                    {sectionIndex > 0 && <div className="nav-menu-divider" aria-hidden="true" />}
                    {section.map(renderNavItem)}
                  </div>
                ))}
              </div>
            )}
          </div>
        </aside>

        <div
          className={[
            'content',
            isLogsPage ? 'content-logs' : '',
            isPluginResourcePage ? 'content-plugin-resource' : '',
          ]
            .filter(Boolean)
            .join(' ')}
          ref={contentRef}
        >
          <main
            className={[
              'main-content',
              isLogsPage ? 'main-content-logs' : '',
              isPluginResourcePage ? 'main-content-plugin-resource' : '',
            ]
              .filter(Boolean)
              .join(' ')}
          >
            <DatabaseMaintenanceBanner />
            <PageTransition
              key={routeBase || 'main'}
              render={(location) => <MainRoutes location={location} routeBase={routeBase} />}
              getRouteOrder={(pathname) => getRouteOrder(stripRouteBase(pathname, routeBase))}
              getTransitionVariant={(fromPathname, toPathname) =>
                getTransitionVariant(
                  stripRouteBase(fromPathname, routeBase),
                  stripRouteBase(toPathname, routeBase)
                )
              }
              scrollContainerRef={contentRef}
            />
          </main>
        </div>
      </div>
    </div>
  );
}

export function MainLayout(props: MainLayoutProps = {}) {
  return (
    <DatabaseMaintenanceProvider>
      <MainLayoutContent {...props} />
    </DatabaseMaintenanceProvider>
  );
}
