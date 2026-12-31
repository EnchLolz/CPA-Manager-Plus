import { useTranslation } from 'react-i18next';
import { EmptyState } from '@/components/ui/EmptyState';

// Panel-only build replacement for UsageAnalyticsPage.
// Keeps the route shell lightweight without pulling ECharts or analytics
// adapters into the single-file Panel Lite bundle.
export function UsageAnalyticsPage() {
  const { t } = useTranslation();

  return (
    <EmptyState
      variant="canvas"
      title={t('usage_analytics.panel_lite_unavailable_title', {
        defaultValue: 'Usage Analytics requires Full Web',
      })}
      description={t('usage_analytics.panel_lite_unavailable_body', {
        defaultValue: 'Open the full Manager web console to inspect usage analytics and charts.',
      })}
    />
  );
}
