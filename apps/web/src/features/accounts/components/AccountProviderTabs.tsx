import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { IconFilterAll, IconKey } from '@/components/ui/icons';
import { getAuthFileIcon, type ResolvedTheme } from '@/features/authFiles/constants';
import { getProviderLabel } from '@/features/accounts/model/accountsPagePresentation';
import { useAuthStore, usePluginCatalogStore } from '@/stores';
import {
  resolvePluginProviderBrand,
  type PluginCatalogSelectorState,
} from '@/stores/usePluginCatalogStore';
import { isReservedBuiltInProvider } from '@/utils/providerKeys';
import styles from './AccountProviderTabs.module.scss';

type AccountProviderTabRow = {
  provider: string;
};

interface AccountProviderTabsProps {
  rows: readonly AccountProviderTabRow[];
  value: string;
  onChange: (provider: string) => void;
  resolvedTheme: ResolvedTheme;
  pluginCatalog?: PluginCatalogSelectorState;
  apiBase?: string;
}

const ALL_PROVIDERS = 'all';

export function AccountProviderTabs({
  rows,
  value,
  onChange,
  resolvedTheme,
  pluginCatalog,
  apiBase,
}: AccountProviderTabsProps) {
  const { t, i18n } = useTranslation();
  const storeApiBase = useAuthStore((state) => state.apiBase);
  const storePluginsEnabled = usePluginCatalogStore((state) => state.pluginsEnabled);
  const storePlugins = usePluginCatalogStore((state) => state.plugins);
  const storeManifests = usePluginCatalogStore((state) => state.manifestsByPluginId);
  const effectiveApiBase = apiBase ?? storeApiBase;
  const effectiveCatalog = useMemo<PluginCatalogSelectorState>(
    () =>
      pluginCatalog ?? {
        pluginsEnabled: storePluginsEnabled,
        plugins: storePlugins,
        manifestsByPluginId: storeManifests,
      },
    [pluginCatalog, storeManifests, storePlugins, storePluginsEnabled]
  );
  const locale = i18n?.resolvedLanguage || i18n?.language || 'en';
  const tabs = useMemo<ReadonlyArray<SegmentedTabItem<string>>>(() => {
    const counts = new Map<string, number>();
    rows.forEach((row) => {
      counts.set(row.provider, (counts.get(row.provider) ?? 0) + 1);
    });

    const providers = Array.from(counts.keys()).sort((left, right) => left.localeCompare(right));
    if (value !== ALL_PROVIDERS && !counts.has(value)) {
      providers.unshift(value);
    }

    const resolveTabMeta = (provider: string) => {
      const isAll = provider === ALL_PROVIDERS;
      if (isAll) {
        return {
          isAll: true,
          label: t('accounts.filter_all'),
          icon: null as string | null,
        };
      }
      const pluginBrand = isReservedBuiltInProvider(provider)
        ? null
        : resolvePluginProviderBrand(
            effectiveCatalog,
            provider,
            resolvedTheme,
            locale,
            effectiveApiBase
          );
      return {
        isAll: false,
        label: getProviderLabel(provider, t, { pluginBrand }),
        icon: getAuthFileIcon(provider, resolvedTheme) ?? (pluginBrand?.logoUrl || null),
      };
    };

    const renderTabLabel = (provider: string, count: number) => {
      const { isAll, label, icon } = resolveTabMeta(provider);

      return (
        <span className={styles.tabContent}>
          <span className={styles.tabIcon} aria-hidden="true">
            {isAll ? (
              <IconFilterAll size={17} />
            ) : icon ? (
              <img className={styles.providerIcon} src={icon} alt="" />
            ) : (
              <IconKey size={16} />
            )}
          </span>
          <span className={styles.tabLabel}>{label}</span>
          <span className={styles.tabCount}>{count}</span>
        </span>
      );
    };

    return [
      {
        id: ALL_PROVIDERS,
        label: renderTabLabel(ALL_PROVIDERS, rows.length),
        title: t('accounts.filter_all'),
      },
      ...providers.map((provider) => ({
        id: provider,
        label: renderTabLabel(provider, counts.get(provider) ?? 0),
        title: resolveTabMeta(provider).label,
      })),
    ];
  }, [effectiveApiBase, effectiveCatalog, locale, resolvedTheme, rows, t, value]);

  return (
    <div className={styles.root}>
      <SegmentedTabs
        items={tabs}
        activeTab={value}
        onChange={onChange}
        ariaLabel={t('accounts.provider_filter')}
        idBase="accounts-provider-filter"
        variant="joined"
        className={styles.tabs}
      />
    </div>
  );
}
