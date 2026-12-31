import type { AuthFileItem } from '@/types/authFile';
import type { UsageVisibleTimeRange } from '@/components/usage/timeRangePresets';

export type MonitoringChannelMeta = {
  key: string;
  name: string;
  baseUrl: string;
  host: string;
  disabled: boolean;
  authIndices: string[];
  modelNames: string[];
};

export type MonitoringAuthMeta = {
  authIndex: string;
  label: string;
  account: string;
  provider: string;
  status: string;
  disabled: boolean;
  unavailable: boolean;
  runtimeOnly: boolean;
  planType: string;
  updatedAt: string;
};

export type MonitoringTimeRange = UsageVisibleTimeRange;

export type MonitoringCustomTimeRange = {
  startMs: number;
  endMs: number;
};

export type MonitoringMetaPayload = {
  authFiles: AuthFileItem[];
  authFilesLoaded: boolean;
  channels: MonitoringChannelMeta[];
  channelsLoaded: boolean;
  error: string;
};
