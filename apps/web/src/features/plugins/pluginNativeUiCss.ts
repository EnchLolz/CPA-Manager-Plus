export const PLUGIN_NATIVE_UI_STYLE_ID = 'cpamp-plugin-native-ui';
export const PLUGIN_NATIVE_UI_VERSION = '1';

// Pure static CSS kit injected only into opted-in same-origin plugin documents.
// All rules live inside `@layer cpamp-base` so host primitives never override
// Tailwind v4 `@layer utilities` or unlayered plugin stylesheets.
export const PLUGIN_NATIVE_UI_CSS = `@layer cpamp-base {
  html[data-cpamp-ui="native"],
  html[data-cpamp-ui="native"] *,
  html[data-cpamp-ui="native"] *::before,
  html[data-cpamp-ui="native"] *::after {
    box-sizing: border-box;
  }

  html[data-cpamp-ui="native"] {
    font-family: var(--font-family);
    -webkit-font-smoothing: antialiased;
    -moz-osx-font-smoothing: grayscale;
    line-height: 1.5;
    background: transparent;
    color: var(--text-primary);
    min-height: 100%;
  }

  html[data-cpamp-ui="native"] body {
    margin: 0;
    font-family: var(--font-family);
    -webkit-font-smoothing: antialiased;
    -moz-osx-font-smoothing: grayscale;
    line-height: 1.5;
    background: transparent;
    color: var(--text-primary);
    min-height: 100%;
  }

  html[data-cpamp-ui="native"] button,
  html[data-cpamp-ui="native"] input,
  html[data-cpamp-ui="native"] textarea,
  html[data-cpamp-ui="native"] select {
    font: inherit;
  }

  html[data-cpamp-ui="native"][data-cpamp-surface="page"][data-cpamp-shell="contained"] body {
    padding: var(--app-gap, 20px);
  }

  @media (max-width: 768px) {
    html[data-cpamp-ui="native"][data-cpamp-surface="page"][data-cpamp-shell="contained"] body {
      padding: 12px;
    }
  }

  html[data-cpamp-ui="native"]::-webkit-scrollbar,
  html[data-cpamp-ui="native"] ::-webkit-scrollbar {
    width: 8px;
    height: 8px;
  }

  html[data-cpamp-ui="native"]::-webkit-scrollbar-track,
  html[data-cpamp-ui="native"] ::-webkit-scrollbar-track {
    background: var(--bg-secondary);
  }

  html[data-cpamp-ui="native"]::-webkit-scrollbar-thumb,
  html[data-cpamp-ui="native"] ::-webkit-scrollbar-thumb {
    background: var(--border-color);
    border-radius: var(--app-radius-pill, 9999px);
  }

  html[data-cpamp-ui="native"]::-webkit-scrollbar-thumb:hover,
  html[data-cpamp-ui="native"] ::-webkit-scrollbar-thumb:hover {
    background: var(--border-hover);
  }

  html[data-cpamp-ui="native"] .cpamp-page {
    display: flex;
    flex-direction: column;
    gap: var(--app-gap, 20px);
    min-width: 0;
  }

  html[data-cpamp-ui="native"] .cpamp-control-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 10px 12px;
    min-width: 0;
    padding: 12px 16px;
    border: 1px solid var(--border-color);
    border-radius: var(--app-radius-lg, 20px);
    background: var(--bg-primary);
    box-shadow: var(--app-specular-highlight);
    backdrop-filter: var(--glass-backdrop-filter);
    -webkit-backdrop-filter: var(--glass-backdrop-filter);
  }

  html[data-cpamp-ui="native"] .cpamp-list-panel {
    display: flex;
    flex-direction: column;
    min-width: 0;
    overflow: hidden;
    border: 1px solid var(--border-color);
    border-radius: var(--app-radius-lg, 20px);
    background: var(--bg-primary);
    box-shadow: var(--app-specular-highlight);
    backdrop-filter: var(--glass-backdrop-filter);
    -webkit-backdrop-filter: var(--glass-backdrop-filter);
  }

  html[data-cpamp-ui="native"] .cpamp-card {
    min-width: 0;
    padding: var(--app-card-padding, 24px);
    border: 1px solid var(--border-color);
    border-radius: var(--app-radius-lg, 20px);
    background: var(--bg-primary);
    box-shadow: var(--app-specular-highlight);
    backdrop-filter: var(--glass-backdrop-filter);
    -webkit-backdrop-filter: var(--glass-backdrop-filter);
  }

  @media (max-width: 768px) {
    html[data-cpamp-ui="native"] .cpamp-control-bar,
    html[data-cpamp-ui="native"] .cpamp-list-panel,
    html[data-cpamp-ui="native"] .cpamp-card {
      border-radius: 16px;
    }

    html[data-cpamp-ui="native"] .cpamp-control-bar {
      padding: 10px 12px;
    }
  }

  html[data-cpamp-ui="native"] .cpamp-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
    height: var(--control-height-md, 36px);
    padding: 0 14px;
    border: 1px solid transparent;
    border-radius: var(--app-radius-sm, 8px);
    background: var(--app-surface-muted);
    color: var(--text-primary);
    font-size: 14px;
    font-weight: 600;
    line-height: 1.2;
    white-space: nowrap;
    text-decoration: none;
    cursor: pointer;
    transition:
      background-color 150ms ease,
      border-color 150ms ease,
      color 150ms ease,
      box-shadow 150ms ease,
      transform 150ms ease;
  }

  html[data-cpamp-ui="native"] .cpamp-btn:focus {
    outline: none;
  }

  html[data-cpamp-ui="native"] .cpamp-btn:focus-visible {
    outline: 2px solid var(--app-input-border-focus, var(--primary-color));
    outline-offset: 2px;
  }

  html[data-cpamp-ui="native"] .cpamp-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
    box-shadow: none;
    transform: none;
  }

  html[data-cpamp-ui="native"] .cpamp-btn-primary {
    background: var(--primary-solid, var(--primary-color));
    border-color: var(--primary-solid, var(--primary-color));
    color: var(--primary-contrast);
    box-shadow: 0 6px 14px -10px color-mix(in srgb, var(--primary-solid, var(--primary-color)) 65%, transparent);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-primary:hover:not(:disabled) {
    background: var(--primary-solid-hover, var(--primary-hover));
    border-color: var(--primary-solid-hover, var(--primary-hover));
    transform: translateY(-1px);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-primary:active:not(:disabled) {
    background: var(--primary-solid-active, var(--primary-active));
    border-color: var(--primary-solid-active, var(--primary-active));
    transform: translateY(0);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-secondary {
    background: var(--app-surface-muted);
    border-color: var(--app-border);
    color: var(--text-secondary);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-secondary:hover:not(:disabled) {
    background: var(--app-accent-soft);
    border-color: var(--border-hover);
    color: var(--primary-text);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-ghost {
    background: transparent;
    border-color: transparent;
    color: var(--text-secondary);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-ghost:hover:not(:disabled) {
    background: var(--app-accent-soft);
    color: var(--primary-text);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-danger {
    background: var(--danger-solid, var(--danger-color));
    border-color: var(--danger-solid, var(--danger-color));
    color: var(--primary-contrast);
  }

  html[data-cpamp-ui="native"] .cpamp-btn-danger:hover:not(:disabled) {
    background: var(--danger-solid-hover, var(--danger-color));
    border-color: var(--danger-solid-hover, var(--danger-color));
  }

  html[data-cpamp-ui="native"] .cpamp-btn-sm {
    height: var(--control-height-sm, 32px);
    padding: 0 12px;
    font-size: 13px;
    gap: 6px;
  }

  html[data-cpamp-ui="native"] .cpamp-btn-xs {
    height: var(--control-height-xs, 28px);
    padding: 0 10px;
    font-size: 12px;
    gap: 6px;
  }

  html[data-cpamp-ui="native"] .cpamp-input {
    width: 100%;
    min-height: var(--control-height-md, 36px);
    padding: 8px 12px;
    border: 1px solid var(--app-input-border, var(--border-color));
    border-radius: var(--app-radius-sm, 8px);
    background-color: var(--app-input-bg, var(--bg-primary));
    color: var(--text-primary);
    font-size: 13px;
    line-height: 1.4;
    transition:
      border-color 150ms ease,
      box-shadow 150ms ease,
      background-color 150ms ease;
  }

  html[data-cpamp-ui="native"] .cpamp-input:focus {
    outline: none;
    background-color: var(--app-input-bg-focus, var(--bg-primary));
    border-color: var(--app-input-border-focus, var(--primary-color));
    box-shadow: 0 0 0 1px var(--app-input-border-focus, var(--primary-color)) inset;
  }

  html[data-cpamp-ui="native"] .cpamp-input:focus-visible {
    outline: 2px solid var(--app-input-border-focus, var(--primary-color));
    outline-offset: 1px;
    border-color: var(--app-input-border, var(--border-color));
    box-shadow: none;
  }

  html[data-cpamp-ui="native"] .cpamp-badge {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    min-height: 22px;
    padding: 2px 10px;
    border-radius: var(--app-radius-pill, 9999px);
    border: 1px solid var(--data-badge-neutral-border);
    background: var(--data-badge-neutral-bg);
    color: var(--data-badge-neutral-text);
    font-size: 12px;
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    line-height: 1.25;
    white-space: nowrap;
  }

  html[data-cpamp-ui="native"] .cpamp-badge-success {
    border-color: var(--data-badge-success-border);
    background: var(--data-badge-success-bg);
    color: var(--data-badge-success-text);
  }

  html[data-cpamp-ui="native"] .cpamp-badge-warning {
    border-color: var(--data-badge-warning-border);
    background: var(--data-badge-warning-bg);
    color: var(--data-badge-warning-text);
  }

  html[data-cpamp-ui="native"] .cpamp-badge-danger {
    border-color: var(--data-badge-danger-border);
    background: var(--data-badge-danger-bg);
    color: var(--data-badge-danger-text);
  }

  html[data-cpamp-ui="native"] .cpamp-badge-info {
    border-color: var(--data-badge-info-border);
    background: var(--data-badge-info-bg);
    color: var(--data-badge-info-text);
  }

  html[data-cpamp-ui="native"] .cpamp-badge-neutral {
    border-color: var(--data-badge-neutral-border);
    background: var(--data-badge-neutral-bg);
    color: var(--data-badge-neutral-text);
  }

  html[data-cpamp-ui="native"] .cpamp-table {
    width: 100%;
    border-collapse: separate;
    border-spacing: 0;
    border: 1px solid var(--border-color);
    border-radius: var(--app-radius-md, 12px);
    background: var(--bg-primary);
    overflow: hidden;
    font-size: 13px;
  }

  html[data-cpamp-ui="native"] .cpamp-table th,
  html[data-cpamp-ui="native"] .cpamp-table td {
    padding: 10px 14px;
    text-align: left;
    border-bottom: 1px solid var(--border-subtle, var(--border-color));
  }

  html[data-cpamp-ui="native"] .cpamp-table th {
    background: var(--surface-subtle-strong, var(--bg-secondary));
    color: var(--text-secondary);
    font-size: 12px;
    font-weight: 700;
    white-space: nowrap;
  }

  html[data-cpamp-ui="native"] .cpamp-table tr:last-child td {
    border-bottom: 0;
  }

  html[data-cpamp-ui="native"] .cpamp-table tbody tr:hover td {
    background: var(--surface-subtle-hover, var(--app-accent-soft));
  }

  html[data-cpamp-ui="native"] .cpamp-empty-state {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 10px;
    padding: 28px 24px;
    border: 1px dashed var(--border-subtle-dashed, var(--border-color));
    border-radius: var(--app-radius-md, 12px);
    background: var(--surface-subtle, var(--bg-secondary));
    color: var(--text-secondary);
    text-align: center;
  }

  html[data-cpamp-ui="native"] .cpamp-drawer-section {
    display: flex;
    flex-direction: column;
    gap: 12px;
    min-width: 0;
    padding: 14px 16px;
    border: 1px solid color-mix(in srgb, var(--border-color) 78%, transparent);
    border-radius: var(--app-radius-md, 12px);
    background: var(--bg-primary);
    box-shadow: var(--app-specular-highlight);
    backdrop-filter: var(--glass-backdrop-filter);
    -webkit-backdrop-filter: var(--glass-backdrop-filter);
  }

  html[data-cpamp-ui="native"] .cpamp-drawer-kv {
    display: grid;
    grid-template-columns: 124px minmax(0, 1fr);
    gap: 8px 12px;
    align-items: baseline;
    min-width: 0;
    padding: 8px 0;
    border-bottom: 1px solid color-mix(in srgb, var(--border-subtle, var(--border-color)) 72%, transparent);
    font-size: 13px;
    line-height: 1.45;
  }

  html[data-cpamp-ui="native"] .cpamp-drawer-kv:last-child {
    padding-bottom: 2px;
    border-bottom: 0;
  }

  @media (max-width: 768px) {
    html[data-cpamp-ui="native"] .cpamp-drawer-kv {
      grid-template-columns: minmax(0, 1fr);
      gap: 4px;
    }
  }

  html[data-cpamp-ui="native"] .cpamp-drawer-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-height: 22px;
    padding: 0 8px;
    border: 1px solid var(--border-subtle, transparent);
    border-radius: var(--app-radius-pill, 9999px);
    background: var(--surface-subtle-strong, var(--app-accent-soft));
    color: var(--primary-text);
    font-size: 11px;
    font-weight: 700;
    line-height: 1;
    white-space: nowrap;
  }

  html[data-cpamp-ui="native"][data-visual-effects="reduced"] {
    --glass-backdrop-filter: none;
    --glass-filter: none;
    --glass-bg: var(--app-surface-strong);
    --card-bg: var(--app-surface-strong);
    --app-surface: var(--app-surface-strong);
  }

  html[data-cpamp-ui="native"][data-visual-effects="reduced"] .cpamp-control-bar,
  html[data-cpamp-ui="native"][data-visual-effects="reduced"] .cpamp-list-panel,
  html[data-cpamp-ui="native"][data-visual-effects="reduced"] .cpamp-card,
  html[data-cpamp-ui="native"][data-visual-effects="reduced"] .cpamp-drawer-section {
    backdrop-filter: none;
    -webkit-backdrop-filter: none;
    background: var(--app-surface-strong);
  }
}
`;
