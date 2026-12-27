import type { TFunction } from 'i18next';
import { SegmentedTabs, type SegmentedTabItem } from '@/components/ui/SegmentedTabs';
import { Select, type SelectOption } from '@/components/ui/Select';
import { IconSearch, IconX } from '@/components/ui/icons';
import type { HistoryFilterGroup } from './credentialHistoryModel';
import styles from './CredentialHistoryPanel.module.scss';

export type CredentialHistoryToolbarProps = {
  searchQuery: string;
  onSearchChange: (next: string) => void;
  providerFilter: string;
  providerOptions: SelectOption[];
  onProviderChange: (next: string) => void;
  filterGroup: HistoryFilterGroup;
  filterTabs: ReadonlyArray<SegmentedTabItem<HistoryFilterGroup>>;
  onFilterGroupChange: (next: HistoryFilterGroup) => void;
  disabled?: boolean;
  t: TFunction;
};

export function CredentialHistoryToolbar({
  searchQuery,
  onSearchChange,
  providerFilter,
  providerOptions,
  onProviderChange,
  filterGroup,
  filterTabs,
  onFilterGroupChange,
  disabled = false,
  t,
}: CredentialHistoryToolbarProps) {
  return (
    <div className={styles.filterControls} data-testid="credential-history-toolbar">
      <div className={styles.searchWrap}>
        <input
          type="search"
          className={styles.searchInput}
          placeholder={t('monitoring.credential_history.search_placeholder')}
          value={searchQuery}
          onChange={(event) => onSearchChange(event.target.value)}
          aria-label={t('monitoring.credential_history.search_placeholder')}
          data-testid="credential-history-search-input"
        />
        {searchQuery ? (
          <button
            type="button"
            className={styles.searchClearBtn}
            onClick={() => onSearchChange('')}
            aria-label={t('monitoring.credential_history.search_clear')}
            data-testid="credential-history-search-clear"
          >
            <IconX size={12} />
          </button>
        ) : (
          <IconSearch size={14} className={styles.searchIcon} aria-hidden="true" />
        )}
      </div>

      <div className={styles.providerSelectWrap}>
        <Select
          size="sm"
          value={providerFilter}
          options={providerOptions}
          onChange={onProviderChange}
          ariaLabel={t('monitoring.credential_history.provider_filter_aria_label')}
          disabled={disabled}
        />
      </div>

      <div className={styles.filterTabsWrap}>
        <SegmentedTabs
          items={filterTabs}
          activeTab={filterGroup}
          ariaLabel={t('monitoring.credential_history.filter_aria_label')}
          onChange={onFilterGroupChange}
          variant="joined"
          roleMode="group"
          responsiveFullWidth={false}
          idBase="credential-history-filter"
        />
      </div>
    </div>
  );
}
