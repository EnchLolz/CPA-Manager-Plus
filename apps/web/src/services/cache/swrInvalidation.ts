import { invalidateSwr } from './swrCache';

const AUTH_INVENTORY_PREFIXES = [
  'auth-files-list',
  'accounts-history-map',
  'monitoring-meta',
  'dashboard-stats',
  'dashboard-health',
] as const;

const API_KEY_PREFIXES = [
  'api-key-aliases',
  'dashboard-stats',
  'dashboard-health',
  'monitoring-meta',
] as const;

const PROVIDER_PREFIXES = [
  'monitoring-meta',
  'dashboard-stats',
  'dashboard-health',
] as const;

const USAGE_ANALYTICS_PREFIXES = [
  'dashboard-summary',
  'monitoring-analytics',
  'model-price-usage-summary',
  'usage-maintenance',
] as const;

const PRICE_PREFIXES = [
  'model-prices',
  'model-price-usage-summary',
  'dashboard-summary',
  'monitoring-analytics',
] as const;

const RUNTIME_PREFIXES = [
  'runtime-status',
  'runtime-usage-status',
  'dashboard-health',
  'dashboard-stats',
] as const;

const GATEWAY_CONFIG_PREFIXES = [
  'api-key-aliases',
  'monitoring-meta',
  'dashboard-stats',
  'dashboard-health',
] as const;

function invalidatePrefixes(prefixes: readonly string[], scopeKey?: string): void {
  for (const prefix of prefixes) {
    invalidateSwr(prefix, scopeKey);
  }
}

export function invalidateAuthInventoryCaches(scopeKey?: string): void {
  invalidatePrefixes(AUTH_INVENTORY_PREFIXES, scopeKey);
}

export function invalidateApiKeyCaches(scopeKey?: string): void {
  invalidatePrefixes(API_KEY_PREFIXES, scopeKey);
}

export function invalidateProviderCaches(scopeKey?: string): void {
  invalidatePrefixes(PROVIDER_PREFIXES, scopeKey);
}

export function invalidateUsageAnalyticsCaches(scopeKey?: string): void {
  invalidatePrefixes(USAGE_ANALYTICS_PREFIXES, scopeKey);
}

export function invalidatePriceCaches(scopeKey?: string): void {
  invalidatePrefixes(PRICE_PREFIXES, scopeKey);
}

export function invalidateRuntimeCaches(scopeKey?: string): void {
  invalidatePrefixes(RUNTIME_PREFIXES, scopeKey);
}

export function invalidateGatewayConfigCaches(scopeKey?: string): void {
  invalidatePrefixes(GATEWAY_CONFIG_PREFIXES, scopeKey);
}
