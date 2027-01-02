import axios from 'axios';

export interface FableQuota {
  observed_at_ms: number;
  remaining?: number;
  reset_ms?: number;
  block?: 'weekly' | 'credits' | 'session' | 'unknown';
  blocked_until_ms?: number;
  /** The plan has no Fable allowance. */
  not_included?: boolean;
}

export interface RoutingAccount {
  fable?: FableQuota;
  name: string;
  auth_index: string;
  priority: number;
  tier?: string;
  cycle_end_ms?: number;
  used_percent?: number;
  pinned?: boolean;
  /** Percentage of traffic steered here while several accounts share the top priority. */
  share?: number;
  /** Ranked without a current quota observation, after accounts with quota left. */
  quota_unknown?: boolean;
  /** Latest failed quota read, kept until one succeeds; 401 means the login was rejected. */
  quota_error?: string;
  quota_error_status?: number;
}

/** A manual "use this credential first" override; until_ms ends it automatically. */
export interface RoutingPin {
  auth_index: string;
  name: string;
  pinned_at_ms: number;
  until_ms?: number;
}

export interface RoutingStatus {
  enabled: boolean;
  strategy: string;
  last_poll_at_ms: number;
  last_applied_at_ms: number;
  /** The automatic order is paused. */
  last_error?: string;
  /** The order is applied but degraded, e.g. some accounts have no current quota. */
  warning?: string;
  order: RoutingAccount[];
  pin?: RoutingPin | null;
}

export type RoutingStatusByProvider = Record<string, RoutingStatus>;

// Go encodes a nil slice as null, including before a worker has an order.
type RoutingResponse = {
  providers?: Record<
    string,
    Omit<RoutingStatus, 'order'> & { order?: RoutingAccount[] | null }
  > | null;
};

const normalizeRouting = (data: RoutingResponse): RoutingStatusByProvider =>
  Object.fromEntries(
    Object.entries(data.providers ?? {}).map(([provider, status]) => [
      provider,
      { ...status, order: status.order ?? [] },
    ])
  );

const authHeaders = (managementKey: string | null | undefined) =>
  managementKey ? { Authorization: `Bearer ${managementKey}` } : undefined;

/** Reads per-provider routing status from the personal manager-server endpoint. */
export const fetchRoutingStatus = async (
  managerServiceBase: string,
  managementKey: string | null | undefined,
  signal?: AbortSignal
): Promise<RoutingStatusByProvider> => {
  const base = managerServiceBase.replace(/\/+$/, '');
  const response = await axios.get<RoutingResponse>(`${base}/v0/management/routing-priority`, {
    timeout: 10_000,
    headers: authHeaders(managementKey),
    signal,
  });
  return normalizeRouting(response.data);
};

/**
 * Pins one credential first for a provider, or clears the pin when authIndex
 * is null. Resolves with the routing status after the worker applied it.
 */
export const setRoutingPin = async (
  managerServiceBase: string,
  managementKey: string | null | undefined,
  provider: string,
  authIndex: string | null
): Promise<RoutingStatusByProvider> => {
  const url = `${managerServiceBase.replace(/\/+$/, '')}/v0/management/routing-priority/pin`;
  const config = { timeout: 60_000, headers: authHeaders(managementKey) };
  const response = authIndex
    ? await axios.put<RoutingResponse>(url, { provider, auth_index: authIndex }, config)
    : await axios.delete<RoutingResponse>(url, { ...config, params: { provider } });
  return normalizeRouting(response.data);
};
