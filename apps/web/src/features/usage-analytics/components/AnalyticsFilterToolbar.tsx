import { useMemo, useState, type ReactNode } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { MobileFilterSheet } from '@/components/common/MobileFilterSheet';
import { PageControlBar } from '@/components/common/PageControlBar';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { Select, type SelectOption } from '@/components/ui/Select';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import {
  IconChartLine,
  IconDownload,
  IconRefreshCw,
  IconSearch,
  IconSlidersHorizontal,
  IconX,
} from '@/components/ui/icons';
import { UsageTimeRangeControl } from '@/components/usage/UsageTimeRangeControl';
import type { UseUsageAnalyticsReturn } from '../hooks/useUsageAnalytics';
import {
  type StableUsageOptionCache,
  buildStableSelectOptions,
  emptyStableOptionCache,
  mergeSelectOptions,
  mergeStableOptionCache,
  stableOptionCachesEqual,
} from '../model/displayHelpers';
import {
  USAGE_ANALYTICS_DEFAULT_FILTERS,
  USAGE_ANALYTICS_TABS,
  buildOptionValues,
  getSelectableApiKeyHash,
  isActiveSelectValue,
  resolveUsageApiKeyLabel,
} from '../model/filters';
import type {
  UsageAnalyticsCacheStatus,
  UsageAnalyticsFiltersState,
  UsageAnalyticsGranularity,
  UsageAnalyticsLatencyFilter,
  UsageAnalyticsStatus,
  UsageAnalyticsTab,
  UsageSelectedFilterKey,
} from '../model/types';
import styles from '../UsageAnalyticsPage.module.scss';

export function AnalyticsFilterToolbar({
  usage,
  advancedOpen,
  onToggleAdvanced,
  onExportCsv,
  canExportCsv,
}: {
  usage: UseUsageAnalyticsReturn;
  advancedOpen: boolean;
  onToggleAdvanced: () => void;
  onExportCsv: () => void;
  canExportCsv: boolean;
}) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const [stableOptionCache, setStableOptionCache] = useState<StableUsageOptionCache>(() =>
    emptyStableOptionCache()
  );
  const [mobileFiltersOpen, setMobileFiltersOpen] = useState(false);

  const allModelOptionLabel = t('monitoring.filter_all_models');
  const allApiKeyOptionLabel = t('usage_analytics.filter_all_api_keys_ua');
  const allProviderOptionLabel = t('usage_analytics.filter_all_providers_ua');
  const allCredentialOptionLabel = t('usage_analytics.filter_all_credentials');
  const allClientCategoryOptionLabel = t('usage_analytics.filter_all_client_categories');
  const allStatusOptionLabel = t('monitoring.filter_all_statuses');
  const allAuthFileOptionLabel = t('usage_analytics.filter_all_auth_files');

  const incomingOptionCache = useMemo<StableUsageOptionCache>(() => {
    const apiKeys = mergeSelectOptions([
      ...usage.facetOptions.apiKeys,
      ...(usage.filterOptions?.api_key_hashes ?? []).flatMap((value) => {
        const hash = getSelectableApiKeyHash(value);
        return hash
          ? [{ value: hash, label: resolveUsageApiKeyLabel(hash, usage.apiKeyDisplayMap) }]
          : [];
      }),
      ...(usage.filterOptions?.api_key_stats ?? []).flatMap((row) => {
        const hash = getSelectableApiKeyHash(row.api_key_hash);
        return hash
          ? [{ value: hash, label: resolveUsageApiKeyLabel(hash, usage.apiKeyDisplayMap) }]
          : [];
      }),
    ]);

    return {
      models: buildOptionValues([
        ...usage.facetOptions.models.map((item) => item.value),
        ...(usage.filterOptions?.models ?? []),
        ...(usage.filterOptions?.model_stats ?? []).map((row) => row.model),
      ]),
      providers: buildOptionValues([
        ...usage.facetOptions.providers.map((item) => item.value),
        ...(usage.filterOptions?.providers ?? []),
      ]),
      authFiles: buildOptionValues([
        ...usage.authFiles,
        ...(usage.filterOptions?.auth_files ?? []),
      ]),
      apiKeys,
    };
  }, [
    usage.apiKeyDisplayMap,
    usage.authFiles,
    usage.facetOptions.apiKeys,
    usage.facetOptions.models,
    usage.facetOptions.providers,
    usage.filterOptions?.api_key_hashes,
    usage.filterOptions?.api_key_stats,
    usage.filterOptions?.auth_files,
    usage.filterOptions?.model_stats,
    usage.filterOptions?.models,
    usage.filterOptions?.providers,
  ]);

  const displayOptionCache = useMemo(
    () => mergeStableOptionCache(stableOptionCache, incomingOptionCache),
    [incomingOptionCache, stableOptionCache]
  );

  const rememberVisibleOptions = () => {
    setStableOptionCache((current) => {
      const next = mergeStableOptionCache(current, incomingOptionCache);
      return stableOptionCachesEqual(current, next) ? current : next;
    });
  };

  const updateFilters = (patch: Partial<UsageAnalyticsFiltersState>) => {
    rememberVisibleOptions();
    usage.setFilters(patch);
  };

  const usageTabItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageAnalyticsTab>>>(
    () =>
      USAGE_ANALYTICS_TABS.map((tab) => ({
        id: tab,
        label: t(`usage_analytics.tab_${tab}`),
      })),
    [t]
  );

  const granularityItems = useMemo<ReadonlyArray<SegmentedTabItem<UsageAnalyticsGranularity>>>(
    () =>
      (['auto', 'hour', 'day'] as UsageAnalyticsGranularity[]).map((granularity) => ({
        id: granularity,
        label: t(`usage_analytics.granularity_${granularity}`),
      })),
    [t]
  );

  const modelOptions = useMemo<SelectOption[]>(
    () =>
      buildStableSelectOptions(allModelOptionLabel, displayOptionCache.models, usage.filters.model),
    [allModelOptionLabel, displayOptionCache.models, usage.filters.model]
  );

  const apiKeyOptions = useMemo<SelectOption[]>(() => {
    const selectedApiKeyHash = getSelectableApiKeyHash(usage.filters.apiKeyHash);
    return [
      { value: 'all', label: allApiKeyOptionLabel },
      ...mergeSelectOptions([
        ...displayOptionCache.apiKeys.map((option) => ({
          value: option.value,
          label: resolveUsageApiKeyLabel(option.value, usage.apiKeyDisplayMap, option.label),
        })),
        ...(selectedApiKeyHash
          ? [
              {
                value: selectedApiKeyHash,
                label: resolveUsageApiKeyLabel(
                  selectedApiKeyHash,
                  usage.apiKeyDisplayMap,
                  null,
                  usage.filters.apiKeyId
                ),
              },
            ]
          : []),
      ]),
    ];
  }, [
    allApiKeyOptionLabel,
    displayOptionCache.apiKeys,
    usage.apiKeyDisplayMap,
    usage.filters.apiKeyHash,
    usage.filters.apiKeyId,
  ]);

  const providerOptions = useMemo<SelectOption[]>(
    () =>
      buildStableSelectOptions(
        allProviderOptionLabel,
        displayOptionCache.providers,
        usage.filters.provider
      ),
    [allProviderOptionLabel, displayOptionCache.providers, usage.filters.provider]
  );

  const credentialOptions = useMemo<SelectOption[]>(() => {
    const base = usage.facetOptions.credentials.map((opt) => ({
      value: opt.value,
      label: opt.label,
    }));
    const active = usage.filters.credential;
    const merged =
      isActiveSelectValue(active) && !base.some((opt) => opt.value === active)
        ? [...base, { value: active, label: active }]
        : base;
    return [{ value: 'all', label: allCredentialOptionLabel }, ...merged];
  }, [allCredentialOptionLabel, usage.facetOptions.credentials, usage.filters.credential]);

  const clientCategoryOptions = useMemo<SelectOption[]>(() => {
    const base = (usage.clientsData?.categories ?? []).map((row) => ({
      value: row.category,
      label: t(`usage_analytics.client_category.${row.category}`, {
        defaultValue: row.category,
      }),
    }));
    const active = usage.filters.clientCategory;
    const merged =
      isActiveSelectValue(active) && !base.some((opt) => opt.value === active)
        ? [
            ...base,
            {
              value: active,
              label: t(`usage_analytics.client_category.${active}`, {
                defaultValue: active,
              }),
            },
          ]
        : base;
    return [{ value: 'all', label: allClientCategoryOptionLabel }, ...merged];
  }, [allClientCategoryOptionLabel, t, usage.clientsData?.categories, usage.filters.clientCategory]);

  const authFileOptions = useMemo<SelectOption[]>(
    () =>
      buildStableSelectOptions(
        allAuthFileOptionLabel,
        displayOptionCache.authFiles,
        usage.filters.authFile
      ),
    [allAuthFileOptionLabel, displayOptionCache.authFiles, usage.filters.authFile]
  );

  const statusOptions: SelectOption[] = [
    { value: 'all', label: allStatusOptionLabel },
    { value: 'success', label: t('usage_analytics.status_success') },
    { value: 'failed', label: t('usage_analytics.status_failed') },
  ];
  const latencyOptions: SelectOption[] = [
    { value: 'all', label: t('usage_analytics.latency_all') },
    { value: '3000', label: t('usage_analytics.latency_over_3000') },
    { value: '10000', label: t('usage_analytics.latency_over_10000') },
    { value: '30000', label: t('usage_analytics.latency_over_30000') },
  ];
  const cacheStatusOptions: SelectOption[] = [
    { value: 'all', label: t('usage_analytics.cache_status_all') },
    { value: 'hit', label: t('usage_analytics.cache_status_hit') },
    { value: 'miss', label: t('usage_analytics.cache_status_miss') },
  ];

  const filtersButtonLabel = t('common.filters', { defaultValue: 'Filters' });
  const findOptionLabel = (options: SelectOption[], value: string) =>
    options.find((option) => option.value === value)?.label ?? value;

  const removableChips: Array<{ key: UsageSelectedFilterKey; text: string }> = [];
  if (isActiveSelectValue(usage.filters.model)) {
    removableChips.push({
      key: 'model',
      text: `${t('usage_analytics.filter_model')}: ${findOptionLabel(modelOptions, usage.filters.model)}`,
    });
  }
  if (isActiveSelectValue(usage.filters.provider)) {
    removableChips.push({
      key: 'provider',
      text: `${t('usage_analytics.filter_provider')}: ${findOptionLabel(providerOptions, usage.filters.provider)}`,
    });
  }
  if (getSelectableApiKeyHash(usage.filters.apiKeyHash) || usage.filters.apiKeyId) {
    removableChips.push({
      key: 'apiKeyHash',
      text: `${t('usage_analytics.filter_api_key')}: ${
        usage.filters.apiKeyHash === '__no_matching_api_key_id__'
          ? usage.filters.apiKeyId || '—'
          : findOptionLabel(apiKeyOptions, usage.filters.apiKeyHash)
      }`,
    });
  }
  if (isActiveSelectValue(usage.filters.credential)) {
    removableChips.push({
      key: 'credential',
      text: `${t('usage_analytics.filter_credential')}: ${findOptionLabel(
        credentialOptions,
        usage.filters.credential
      )}`,
    });
  }
  if (isActiveSelectValue(usage.filters.clientCategory)) {
    removableChips.push({
      key: 'clientCategory',
      text: `${t('usage_analytics.filter_client_category')}: ${findOptionLabel(
        clientCategoryOptions,
        usage.filters.clientCategory
      )}`,
    });
  }
  if (usage.filters.status !== 'all') {
    removableChips.push({
      key: 'status',
      text: `${t('usage_analytics.filter_status')}: ${findOptionLabel(statusOptions, usage.filters.status)}`,
    });
  }
  if (isActiveSelectValue(usage.filters.authFile)) {
    removableChips.push({
      key: 'authFile',
      text: `${t('usage_analytics.filter_auth_file')}: ${findOptionLabel(authFileOptions, usage.filters.authFile)}`,
    });
  }
  if (usage.filters.minLatencyMs !== 'all') {
    removableChips.push({
      key: 'minLatencyMs',
      text: `${t('usage_analytics.filter_latency')}: ${findOptionLabel(
        latencyOptions,
        usage.filters.minLatencyMs
      )}`,
    });
  }
  if (usage.filters.cacheStatus !== 'all') {
    removableChips.push({
      key: 'cacheStatus',
      text: `${t('usage_analytics.filter_cache_status')}: ${findOptionLabel(
        cacheStatusOptions,
        usage.filters.cacheStatus
      )}`,
    });
  }

  const hasAnyActiveFilter =
    removableChips.length > 0 ||
    Boolean(usage.filters.searchQuery.trim()) ||
    Boolean(usage.filters.apiKeyKeyword.trim()) ||
    usage.filters.timeRange !== USAGE_ANALYTICS_DEFAULT_FILTERS.timeRange ||
    usage.filters.granularity !== 'auto' ||
    usage.filters.apiKeyHash === '__no_matching_api_key_id__';
  const isRhythmTab = usage.activeTab === 'rhythm';
  const activeMobileFilterCount =
    removableChips.length + (!isRhythmTab && usage.filters.granularity !== 'auto' ? 1 : 0);
  const activeResolvedGranularity =
    usage.activeTab === 'rhythm'
      ? usage.resolvedGranularity
      : usage.activeTab === 'performance'
        ? (usage.telemetryData?.window.granularity ?? usage.resolvedGranularity)
        : usage.cubeResolvedGranularity;
  const activeResolvedGranularityLabel = t(
    `usage_analytics.granularity_${activeResolvedGranularity}`,
    { defaultValue: activeResolvedGranularity }
  );
  const mobileFilterSummary =
    removableChips.length > 0
      ? removableChips.map((chip) => chip.text).join(' · ')
      : `${activeResolvedGranularityLabel} · ${t('common.all_filters', {
          defaultValue: 'All filters',
        })}`;

  const renderPrimaryFilterSelects = (): ReactNode => (
    <>
      <Select
        value={usage.filters.model}
        options={modelOptions}
        onChange={(model) => updateFilters({ model })}
        ariaLabel={t('usage_analytics.filter_model')}
        triggerClassName={styles.filterSelectTrigger}
      />
      <Select
        value={usage.filters.provider}
        options={providerOptions}
        onChange={(provider) => updateFilters({ provider })}
        ariaLabel={t('usage_analytics.filter_provider')}
        triggerClassName={styles.filterSelectTrigger}
      />
      <Select
        value={getSelectableApiKeyHash(usage.filters.apiKeyHash) || 'all'}
        options={apiKeyOptions}
        onChange={(apiKeyHash) => updateFilters({ apiKeyHash })}
        ariaLabel={t('usage_analytics.filter_api_key')}
        triggerClassName={styles.filterSelectTrigger}
      />
      <Select
        value={usage.filters.credential}
        options={credentialOptions}
        onChange={(credential) => updateFilters({ credential })}
        ariaLabel={t('usage_analytics.filter_credential')}
        triggerClassName={styles.filterSelectTrigger}
      />
      <Select
        value={usage.filters.clientCategory}
        options={clientCategoryOptions}
        onChange={(clientCategory) => updateFilters({ clientCategory })}
        ariaLabel={t('usage_analytics.filter_client_category')}
        triggerClassName={styles.filterSelectTrigger}
      />
      <Select
        value={usage.filters.status}
        options={statusOptions}
        onChange={(status) => updateFilters({ status: status as UsageAnalyticsStatus })}
        ariaLabel={t('usage_analytics.filter_status')}
        triggerClassName={styles.filterSelectTrigger}
      />
    </>
  );

  const renderAdvancedFilterSelects = (): ReactNode => (
    <>
      <label className={styles.filterGroup}>
        <Select
          value={usage.filters.authFile}
          options={authFileOptions}
          onChange={(authFile) => updateFilters({ authFile })}
          ariaLabel={t('usage_analytics.filter_auth_file')}
        />
      </label>
      <label className={styles.filterGroup}>
        <Select
          value={usage.filters.minLatencyMs}
          options={latencyOptions}
          onChange={(minLatencyMs) =>
            updateFilters({
              minLatencyMs: minLatencyMs as UsageAnalyticsLatencyFilter,
            })
          }
          ariaLabel={t('usage_analytics.filter_latency')}
        />
      </label>
      <label className={styles.filterGroup}>
        <Select
          value={usage.filters.cacheStatus}
          options={cacheStatusOptions}
          onChange={(cacheStatus) =>
            updateFilters({ cacheStatus: cacheStatus as UsageAnalyticsCacheStatus })
          }
          ariaLabel={t('usage_analytics.filter_cache_status')}
        />
      </label>
    </>
  );

  return (
    <PageControlBar
      leading={
        <SegmentedTabs
          items={usageTabItems}
          activeTab={usage.activeTab}
          onChange={usage.setActiveTab}
          ariaLabel={t('usage_analytics.tabs_label')}
          idBase="usage-analytics-tab"
          size="md"
          className={styles.tabs}
        />
      }
      actions={
        <>
          {!isRhythmTab ? (
            <span className={styles.filterMeta}>
              {t('usage_analytics.resolved_granularity', {
                granularity: activeResolvedGranularityLabel,
              })}
            </span>
          ) : null}
          <span className={styles.filterMeta}>
            {usage.lastRefreshedAt
              ? t('usage_analytics.updated_at', {
                  time: usage.lastRefreshedAt.toLocaleTimeString(i18n.language),
                })
              : t('usage_analytics.awaiting_refresh')}
          </span>
          {usage.activeTab === 'insights' ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              aria-pressed={usage.compare}
              data-testid="usage-analytics-compare-toggle"
              className={usage.compare ? styles.compareToggleActive : ''}
              onClick={() => usage.setCompare(!usage.compare)}
            >
              <IconChartLine size={15} />
              {t('usage_analytics.compare_toggle')}
            </Button>
          ) : null}
          <Button
            variant="secondary"
            size="sm"
            data-testid="usage-analytics-export-csv"
            onClick={onExportCsv}
            disabled={!canExportCsv}
            title={
              usage.activeDataStale || usage.isTransitioning
                ? t('usage_analytics.transitioning_hint')
                : canExportCsv
                  ? t('usage_analytics.export_csv_hint')
                  : t('usage_analytics.export_empty')
            }
          >
            <IconDownload size={15} />
            {t('usage_analytics.export')}
          </Button>
          {!__PANEL_LITE__ ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              data-testid="usage-analytics-annual-review"
              onClick={() => navigate('/annual-review', { state: { from: '/usage-analytics' } })}
              title={t('wrapped.entry_button_tooltip')}
            >
              {t('wrapped.entry_button_label')}
            </Button>
          ) : null}
          <Button
            variant="secondary"
            size="sm"
            onClick={usage.refresh}
            disabled={usage.loading}
          >
            <IconRefreshCw size={15} />
            {t('common.refresh')}
          </Button>
        </>
      }
      toolbar={
        <>
          <div className={styles.controlsToolbar}>
            <div className={styles.controlBar}>
              <div className={styles.controlTimeRange}>
                <UsageTimeRangeControl
                  value={usage.filters.timeRange}
                  customRange={usage.filters.customRange}
                  t={t}
                  ariaLabel={t('usage_analytics.filter_time_range')}
                  onPresetChange={(timeRange) => {
                    updateFilters({ timeRange });
                  }}
                  onCustomRangeApply={(range) =>
                    updateFilters({ timeRange: 'custom', customRange: range })
                  }
                />
              </div>

              {!isRhythmTab ? (
                <SegmentedTabs<UsageAnalyticsGranularity>
                  variant="joined"
                  roleMode="group"
                  allowReselect
                  responsiveFullWidth={false}
                  ariaLabel={t('usage_analytics.filter_granularity')}
                  activeTab={usage.filters.granularity}
                  onChange={(granularity) => updateFilters({ granularity })}
                  className={styles.controlSegmented}
                  items={granularityItems}
                />
              ) : null}

              <div className={styles.scopeSearchWrap}>
                <Input
                  value={usage.filters.searchQuery}
                  onChange={(event) => updateFilters({ searchQuery: event.target.value })}
                  aria-label={t('usage_analytics.filter_search')}
                  placeholder={
                    usage.activeTab === 'insights'
                      ? t('usage_analytics.filter_search_placeholder_insights')
                      : t('usage_analytics.filter_search_placeholder')
                  }
                  className={styles.scopeSearchInput}
                  rightElement={
                    usage.filters.searchQuery.trim() ? (
                      <button
                        type="button"
                        className={styles.scopeSearchClear}
                        onClick={() => updateFilters({ searchQuery: '' })}
                        aria-label={t('usage_analytics.filter_search_clear')}
                      >
                        <IconX size={14} />
                      </button>
                    ) : (
                      <IconSearch size={16} className={styles.searchIcon} />
                    )
                  }
                />
              </div>

              <div className={styles.refreshControls}>
                {hasAnyActiveFilter ? (
                  <Button type="button" variant="secondary" size="sm" onClick={usage.resetFilters}>
                    {t('usage_analytics.clear_all')}
                  </Button>
                ) : null}
                <Button type="button" variant="secondary" size="sm" onClick={onToggleAdvanced}>
                  {advancedOpen
                    ? t('usage_analytics.hide_advanced_filters')
                    : t('usage_analytics.show_advanced_filters')}
                </Button>
              </div>
            </div>

            <div className={styles.filterBar}>
              <div className={styles.mobileFilterActions}>
                <Button
                  variant="secondary"
                  size="sm"
                  className={styles.mobileFilterButton}
                  onClick={() => setMobileFiltersOpen(true)}
                  aria-label={filtersButtonLabel}
                >
                  <IconSlidersHorizontal size={15} />
                  <span>{filtersButtonLabel}</span>
                  {activeMobileFilterCount > 0 ? (
                    <span className={styles.mobileFilterCount}>{activeMobileFilterCount}</span>
                  ) : null}
                </Button>
                <span className={styles.mobileFilterSummary} title={mobileFilterSummary}>
                  {mobileFilterSummary}
                </span>
              </div>
              <div className={styles.filterGridSix}>{renderPrimaryFilterSelects()}</div>
            </div>

            {removableChips.length > 0 ? (
              <div className={styles.activeFilterChipBar} data-testid="active-filter-chip-bar">
                <div className={styles.activeFilterChipList}>
                  {removableChips.map((chip) => (
                    <button
                      key={chip.key}
                      type="button"
                      className={styles.activeFilterChip}
                      data-testid={`active-filter-chip-${chip.key}`}
                      onClick={() => usage.clearFilter(chip.key)}
                    >
                      <span>{chip.text}</span>
                      <IconX size={12} aria-hidden="true" />
                    </button>
                  ))}
                </div>
                <div className={styles.activeFilterChipMeta}>
                  <span
                    className={styles.narrowedCountLabel}
                    data-testid="narrowed-filter-count"
                  >
                    {t('usage_analytics.narrowed_filter_count', {
                      count: removableChips.length,
                    })}
                  </span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={usage.resetFilters}
                  >
                    {t('usage_analytics.clear_all')}
                  </Button>
                </div>
              </div>
            ) : null}

            {advancedOpen ? (
              <div className={styles.advancedPanel}>
                <div className={styles.advancedGrid}>{renderAdvancedFilterSelects()}</div>
              </div>
            ) : null}
          </div>
          <MobileFilterSheet
            open={mobileFiltersOpen}
            title={filtersButtonLabel}
            summary={mobileFilterSummary}
            resetLabel={t('common.reset')}
            confirmLabel={t('common.confirm')}
            closeLabel={t('common.close')}
            titleId="usage-analytics-mobile-filter-title"
            onClose={() => setMobileFiltersOpen(false)}
            onReset={() => {
              usage.resetFilters();
              setMobileFiltersOpen(false);
            }}
            resetDisabled={activeMobileFilterCount === 0 && !usage.filters.searchQuery.trim()}
          >
            <div className={styles.mobileFilterSheetStack}>
              {!isRhythmTab ? (
                <SegmentedTabs<UsageAnalyticsGranularity>
                  variant="joined"
                  roleMode="group"
                  allowReselect
                  fullWidth
                  equalWidth
                  ariaLabel={t('usage_analytics.filter_granularity')}
                  activeTab={usage.filters.granularity}
                  onChange={(granularity) => updateFilters({ granularity })}
                  items={granularityItems}
                />
              ) : null}
              {renderPrimaryFilterSelects()}
              {renderAdvancedFilterSelects()}
              <div className={styles.mobileFilterSheetMeta}>
                {!isRhythmTab ? (
                  <span>
                    {t('usage_analytics.resolved_granularity', {
                      granularity: activeResolvedGranularityLabel,
                    })}
                  </span>
                ) : null}
                <span>
                  {usage.lastRefreshedAt
                    ? t('usage_analytics.updated_at', {
                        time: usage.lastRefreshedAt.toLocaleTimeString(i18n.language),
                      })
                    : t('usage_analytics.awaiting_refresh')}
                </span>
              </div>
            </div>
          </MobileFilterSheet>
        </>
      }
    />
  );
}
