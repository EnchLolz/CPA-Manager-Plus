import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';
import { MonitoringDatabaseMaintenanceHint } from './MonitoringDatabaseMaintenanceHint';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));

describe('MonitoringDatabaseMaintenanceHint', () => {
  it('warns before a degraded Request Monitoring query is run', () => {
    const markup = renderToStaticMarkup(
      <MonitoringDatabaseMaintenanceHint performanceDegraded longRange={false} />
    );

    expect(markup).toContain('monitoring.database_maintenance_hint_title');
    expect(markup).toContain('monitoring.database_maintenance_hint_body');
    expect(markup).not.toContain('monitoring.database_maintenance_long_range_hint');
  });

  it('adds a soft warning for long time ranges without blocking the query', () => {
    const markup = renderToStaticMarkup(
      <MonitoringDatabaseMaintenanceHint performanceDegraded longRange />
    );

    expect(markup).toContain('monitoring.database_maintenance_long_range_hint');
    expect(markup).not.toContain('disabled');
  });

  it('stays hidden while database maintenance is clean', () => {
    expect(
      renderToStaticMarkup(
        <MonitoringDatabaseMaintenanceHint performanceDegraded={false} longRange />
      )
    ).toBe('');
  });

  it('stays hidden when the global banner is visible or maintenance is actively running', () => {
    expect(
      renderToStaticMarkup(
        <MonitoringDatabaseMaintenanceHint
          performanceDegraded
          longRange
          bannerCollapsed={false}
        />
      )
    ).toBe('');
    expect(
      renderToStaticMarkup(
        <MonitoringDatabaseMaintenanceHint
          performanceDegraded
          longRange
          bannerCollapsed
          maintenanceActive
        />
      )
    ).toBe('');
  });

  it('renders inline start and details actions when banner is collapsed and optimization can start', () => {
    const markup = renderToStaticMarkup(
      <MonitoringDatabaseMaintenanceHint
        performanceDegraded
        longRange={false}
        bannerCollapsed
        canStart
        onStart={() => {}}
        onShowDetails={() => {}}
      />
    );
    expect(markup).toContain('database_maintenance.action_start');
    expect(markup).toContain('database_maintenance.action_details');
    expect(markup).not.toContain('database_maintenance.subscribe_gap_confirm_text');
  });

  it('shows upfront subscribe-gap notice beside the start button when subscribeGapWarning is true', () => {
    const withStart = renderToStaticMarkup(
      <MonitoringDatabaseMaintenanceHint
        performanceDegraded
        longRange={false}
        bannerCollapsed
        canStart
        subscribeGapWarning
        onStart={() => {}}
      />
    );
    expect(withStart).toContain('database_maintenance.subscribe_gap_confirm_text');
    expect(withStart).toContain('database_maintenance.action_start');

    const readOnly = renderToStaticMarkup(
      <MonitoringDatabaseMaintenanceHint
        performanceDegraded
        longRange={false}
        bannerCollapsed
        canStart={false}
        subscribeGapWarning
      />
    );
    expect(readOnly).not.toContain('database_maintenance.subscribe_gap_confirm_text');
  });
});
