import axios, { type AxiosRequestConfig } from 'axios';
import type { UsagePayload } from '@/entities/monitoring';
import type { QuotaModelScope } from '@/types';
import { clearSwrCache } from '@/services/cache/swrCache';
import { normalizeApiBase } from '@/utils/connection';
import { isProxyRedirectFailure, withSameOriginEdgeAuthAxiosConfig } from '@/utils/edgeAuthCookies';
import { isValidHeaderCredentialValue } from '@/utils/headerCredential';
import type { ModelPrice } from '@/utils/usage';
import type { AnalyticsTelemetryDimension, AnalyticsTpsMode } from './usageServiceIdentity';
import type { UsageServiceHistoricalBackfillStatus } from './historicalBackfill';
import {
  isValidCredentialHistoryActionRequest,
  normalizeCredentialHistoryActionResponse,
  normalizeCredentialHistoryStatus,
  type CredentialHistoryActionRequest,
  type CredentialHistoryActionResponse,
  type CredentialHistoryStatus,
} from './credentialHistory';

const USAGE_SERVICE_ERROR_CODES = new Set([
  'request_failed',
  'connection_env_managed',
  'retention_env_managed',
  'cpa_connection_already_bound',
  'cpa_connection_required',
  'cpa_connection_required_for_monitoring',
  'management_api_validation_failed',
  'management_api_config_failed',
  'cpa_usage_retention_invalid',
  'poll_interval_exceeds_retention',
  'invalid_time_zone',
  'enable_cpa_usage_statistics_failed',
  'setup_env_managed',
  'invalid_existing_management_key',
  'invalid_admin_key',
  'invalid_management_key',
  'usage_service_not_configured',
  'prices_required',
  'api_key_aliases_required',
  'api_key_alias_duplicate',
  'model_price_sync_failed',
  'model_price_structure_locked_by_usage_archive',
  'model_price_association_conflict',
  'model_price_candidate_stale',
  'management_rejected',
  'target_moved',
  'external_management_key_rejected',
  'external_target_moved',
  'external_cpa_authority_unavailable',
  'method_not_allowed',
  'account_processing_policy_env_locked',
  'usage_import_session_invalid_request',
  'usage_import_session_not_found',
  'usage_import_session_conflict',
  'usage_import_session_file_mismatch',
  'usage_import_session_too_large',
  'usage_import_session_quota_exceeded',
  'usage_import_session_limit_exceeded',
  'usage_import_session_unavailable',
  'historical_backfill_pending',
  'usage_archive_invalid_id',
  'usage_archive_invalid_request',
  'usage_archive_request_too_large',
  'usage_archive_no_events',
  'usage_archive_maintenance_locked',
  'usage_archive_invalid_state',
  'usage_archive_cancel_unsafe',
  'usage_archive_cancel_published',
  'usage_archive_cancel_cleanup_failed',
  'usage_archive_coverage_incomplete',
  'usage_archive_delete_unavailable',
  'usage_archive_not_found',
  'usage_archive_unavailable',
  'database_maintenance_active',
  'self_update_active',
  'archive_active',
  'historical_backfill_active',
  'subscribe_gap_ack_required',
  'offline_maintenance_required',
  'insufficient_disk_space',
  'startup_write_freeze',
  'operation_mismatch',
  'history_stale',
]);

export interface UsageServiceApiError extends Error {
  status?: number;
  code?: string;
  details?: unknown;
  data?: unknown;
  proxyRedirect?: boolean;
}

export interface UsageServiceInfo {
  service?: string;
  mode?: string;
  startedAt?: number;
  configured?: boolean;
  adminReady?: boolean;
  projectInitialized?: boolean;
  setupRequired?: boolean;
  migrationStatus?: string;
  dataKeyReady?: boolean;
  hasHistoricalData?: boolean;
}

export interface UsageServiceCollectorStatus {
  collector?: string;
  upstream?: string;
  mode?: string;
  transport?: string;
  queue?: string;
  lastConsumedAt?: number;
  lastInsertedAt?: number;
  totalInserted?: number;
  totalSkipped?: number;
  deadLetters?: number;
  lastError?: string;
}

export interface UsageServiceCheckpointStatus {
  mode?: string;
  busy?: number;
  logFrames?: number;
  checkpointedFrames?: number;
  executedAtMs?: number;
  durationMs?: number;
  lastTruncateAttemptAtMs?: number;
  error?: string;
}

export interface UsageServiceDatabaseStatus {
  databaseBytes?: number;
  walBytes?: number;
  shmBytes?: number;
  totalBytes?: number;
  journalSizeLimitBytes?: number;
  checkpoint?: UsageServiceCheckpointStatus;
}

export type UsageServiceDatabaseMaintenanceReason =
  | 'deferred_indexes'
  | 'offline_derived_cleanup'
  | 'offline_quota_snapshot_migration'
  | 'legacy_index_replacement'
  | string;

export type UsageServiceDatabaseMaintenanceExecutionState =
  | 'idle'
  | 'auto_pending'
  | 'running'
  | 'pausing'
  | 'completed'
  | 'failed'
  | 'offline_only';

export type UsageServiceDatabaseMaintenanceMode = '' | 'auto' | 'manual';

export type UsageServiceDatabaseMaintenanceEligibility =
  | 'auto'
  | 'manual_recommended'
  | 'offline_only';

export type UsageServiceDatabaseMaintenanceStepKind = 'query_index' | 'draining_queue' | string;

export type UsageServiceDatabaseMaintenanceBlockedReasonCode =
  | ''
  | 'self_update_active'
  | 'archive_active'
  | 'historical_backfill_active'
  | 'insufficient_disk_space'
  | 'subscribe_mode'
  | 'retention_unverified'
  | 'retention_budget_too_short'
  | 'startup_write_freeze'
  | 'offline_only_items'
  | 'pending_receipts'
  | string;

export type UsageServiceDatabaseMaintenanceErrorCode =
  | ''
  | 'disk_full'
  | 'sqlite_busy'
  | 'step_failed'
  | 'quiesce_timeout'
  | 'collector_backlog_deferred'
  | 'preempted_by_self_update'
  | 'cancelled'
  | string;

export interface UsageServiceDatabaseMaintenanceExecution {
  operationId: string;
  state: UsageServiceDatabaseMaintenanceExecutionState;
  mode?: UsageServiceDatabaseMaintenanceMode;
  eligibility: UsageServiceDatabaseMaintenanceEligibility;
  onlineEligibleCount: number;
  offlineOnlyCount: number;
  dbSizeBytes: number;
  walSizeBytes: number;
  diskSpaceOk: boolean;
  subscribeGapWarning: boolean;
  totalSteps: number;
  completedSteps: number;
  currentStepKind?: UsageServiceDatabaseMaintenanceStepKind;
  canStart: boolean;
  canCancel: boolean;
  cancelRequested: boolean;
  blockedReasonCode: UsageServiceDatabaseMaintenanceBlockedReasonCode;
  lastErrorCode: UsageServiceDatabaseMaintenanceErrorCode;
  startedAtMs: number;
  updatedAtMs: number;
  finishedAtMs: number;
}

export interface UsageServiceDatabaseMaintenanceStatus {
  required: boolean;
  performanceDegraded: boolean;
  deferredIndexes: number;
  offlineJobs: number;
  reasons: UsageServiceDatabaseMaintenanceReason[];
  command?: string;
  execution?: UsageServiceDatabaseMaintenanceExecution;
}

export interface UsageServiceDatabaseMaintenanceRunOptions {
  acknowledgeSubscribeGap?: boolean;
}

export interface UsageServiceDatabaseMaintenanceActionResponse {
  databaseMaintenance: UsageServiceDatabaseMaintenanceStatus;
}

export interface UsageServiceDataMigrationStatus {
  name: string;
  status: string;
  lastEventId: number;
  targetEventId: number;
  processedRows: number;
  changedRows: number;
  appliedRows: number;
  startedAtMs?: number;
  updatedAtMs?: number;
  finishedAtMs?: number;
}

export interface UsageServiceStatus {
  service?: string;
  dbPath?: string;
  events?: number;
  deadLetters?: number;
  collector?: UsageServiceCollectorStatus;
  database?: UsageServiceDatabaseStatus;
  databaseMaintenance?: UsageServiceDatabaseMaintenanceStatus;
  historicalBackfill?: UsageServiceHistoricalBackfillStatus;
  dataMigration?: UsageServiceDataMigrationStatus;
}

export type UsageServiceStatusScope = 'database-maintenance';

export interface AccountPolicyCapability {
  enabled: boolean;
  configured?: boolean;
  source?: string;
  locked?: boolean;
  envKey: string;
  configFileKey: string;
  dependsOn?: string;
}

export interface AccountProcessingPolicy {
  source: string;
  updatedAtMs?: number;
  codexQuotaCooldown: AccountPolicyCapability;
  authIssueQueue: AccountPolicyCapability;
  authIssueAutoDisable: AccountPolicyCapability;
}

export interface AccountProcessingPolicyPatch {
  codexQuotaCooldownEnabled?: boolean;
  authIssueQueueEnabled?: boolean;
  authIssueAutoDisableEnabled?: boolean;
}

export interface QuotaCooldownInfo {
  cooldownId?: number;
  updatedAtMs?: number;
  authFileName: string;
  authIndex?: string;
  accountId?: string;
  accountSnapshot?: string;
  identityConflict?: boolean;
  earlyRecoveryBlocked?: boolean;
  provider?: string;
  owner?: string;
  reasonCode?: string;
  windowKind?: 'five_hour' | 'weekly' | 'monthly' | 'rolling_24h' | 'unknown' | string;
  recoverAtMs: number;
  disabledAtMs?: number;
  createdAtMs?: number;
  evidence?: ProviderUsageMetadata;
}

export interface QuotaCooldownsResponse {
  items: QuotaCooldownInfo[];
}

export type QuotaCooldownRecoveryRequest =
  | ({
      cooldownId: number;
      updatedAtMs: number;
      authFileName: string;
      authIndex: string;
      provider: 'codex';
    } & (
      | {
          mode?: never;
        }
      | {
          mode: 'conditional';
          expectedAccountId?: string;
          expectedAccountSnapshot?: string;
        }
    ))
  | {
      cooldownId: number;
      updatedAtMs: number;
      authFileName: string;
      authIndex: string;
      provider: 'claude';
      mode: 'conditional';
      expectedAccountSnapshot?: string;
    };

export interface QuotaCooldownRecoveryResponse {
  recovered: boolean;
  reason?: string;
}

export interface UsageServiceSetupRequest {
  cpaBaseUrl: string;
  cpaManagementKey: string;
  managementKey?: string;
  collectorMode?: string;
  queue?: string;
  popSide?: string;
  batchSize?: number;
  pollIntervalMs?: number;
  queryLimit?: number;
  tlsSkipVerify?: boolean;
  ensureUsageStatisticsEnabled?: boolean;
  requestMonitoringEnabled?: boolean;
}

export interface ManagerCPAConnectionConfig {
  cpaBaseUrl: string;
  managementKeyConfigured?: boolean;
  /** Write-only. Responses never include the saved CPA Management Key. */
  managementKey?: string;
}

export interface ManagerCollectorConfig {
  enabled?: boolean;
  collectorMode: string;
  queue: string;
  popSide: string;
  batchSize: number;
  pollIntervalMs: number;
  queryLimit: number;
  tlsSkipVerify?: boolean;
}

export interface ManagerExternalUsageServiceConfig {
  enabled: boolean;
  serviceBase: string;
}
export interface ManagerRetentionConfig {
  enabled?: boolean;
  retentionDays: number;
  envLocked?: boolean;
  enabledEnvLocked?: boolean;
  retentionDaysEnvLocked?: boolean;
}

export type ManagerCodexInspectionScheduleMode = 'interval' | 'time_points';
export type ManagerCodexInspectionAutoActionMode = 'none' | 'enable' | 'disable' | 'delete';

export interface ManagerCodexInspectionScheduleConfig {
  mode?: ManagerCodexInspectionScheduleMode | string;
  timePoints?: string[];
  intervalMinutes?: number;
  timeZone?: string;
}

export interface ManagerCodexInspectionConfig {
  enabled?: boolean;
  schedule?: ManagerCodexInspectionScheduleConfig;
  targetTypes?: string[];
  targetType?: string;
  workers?: number;
  deleteWorkers?: number;
  timeout?: number;
  retries?: number;
  userAgent?: string;
  xaiInferenceUserAgent?: string;
  xaiInferenceEnabled?: boolean;
  xaiInferenceModel?: string;
  xaiInferencePrompt?: string;
  usedPercentThreshold?: number;
  quotaWindowMode?: 'either' | 'five_hour' | 'long' | string;
  sampleSize?: number;
  autoActionMode?: ManagerCodexInspectionAutoActionMode | string;
  autoRecoverEnabled?: boolean;
}

export interface ManagerConfig {
  cpaConnection: ManagerCPAConnectionConfig;
  collector: ManagerCollectorConfig;
  codexInspection?: ManagerCodexInspectionConfig;
  externalUsageService: ManagerExternalUsageServiceConfig;
  retention?: ManagerRetentionConfig;
  updatedAtMs?: number;
}

export interface CPAUsageConfig {
  usageStatisticsEnabled: boolean;
  redisUsageQueueRetentionSeconds: number;
  retentionSourceDefault?: boolean;
}

export interface ManagerConfigResponse {
  config: ManagerConfig;
  source?: 'env' | 'db' | '';
  runtimeMode?: 'embedded' | 'external' | '';
  cpaUsage?: CPAUsageConfig;
}
export interface UsageArchivePreview {
  cutoff_timestamp_ms: number;
  target_event_id: number;
  event_count: number;
  estimated_bytes: number;
  min_timestamp_ms?: number;
  max_timestamp_ms?: number;
}

export interface UsageArchiveProgressSummary {
  phase: string;
  current: number;
  total: number;
  unit?: string;
  updated_at_ms?: number;
}

export interface UsageArchiveRunSummary {
  id: string;
  mode: string;
  status: string;
  resume_status?: string;
  requested_stage?: string;
  progress?: UsageArchiveProgressSummary;
  cutoff_timestamp_ms: number;
  target_event_id: number;
  event_count: number;
  estimated_bytes: number;
  last_archived_event_id: number;
  archived_event_count: number;
  archived_uncompressed_bytes: number;
  archived_compressed_bytes: number;
  last_deleted_event_id: number;
  deleted_event_count: number;
  created_at_ms: number;
  updated_at_ms: number;
  started_at_ms?: number;
  archived_at_ms?: number;
  verified_at_ms?: number;
  delete_started_at_ms?: number;
  completed_at_ms?: number;
  has_error: boolean;
}

export interface UsageArchiveSegmentSummary {
  run_id: string;
  sequence: number;
  status: string;
  first_event_id: number;
  last_event_id: number;
  min_timestamp_ms: number;
  max_timestamp_ms: number;
  event_count: number;
  uncompressed_bytes: number;
  compressed_bytes: number;
  created_at_ms: number;
  verified_at_ms?: number;
}

export interface UsageArchiveStatusSummary {
  run: UsageArchiveRunSummary;
  segments: UsageArchiveSegmentSummary[];
}

export interface UsageArchiveList {
  runs: UsageArchiveRunSummary[];
  total: number;
  status_counts?: Record<string, number>;
  next_cursor?: string;
}

export interface UsageMaintenanceLock {
  run_id: string;
  operation: string;
  acquired_at_ms: number;
  updated_at_ms: number;
}

export interface UsageMaintenanceStorage {
  page_size: number;
  page_count: number;
  freelist_count: number;
  reclaimable_bytes: number;
  database_bytes: number;
  wal_bytes: number;
  shm_bytes: number;
  total_bytes: number;
}

export interface UsageMaintenanceCoverage {
  status: string;
  watermark_event_id: number;
  target_event_id: number;
  complete: boolean;
}

export interface UsageMaintenanceStatus {
  raw_event_count: number;
  raw_min_timestamp_ms: number;
  raw_max_timestamp_ms: number;
  raw_archived_event_count: number;
  raw_deleted_event_count: number;
  active_run?: UsageArchiveRunSummary;
  active_lock?: UsageMaintenanceLock;
  migration?: {
    name: string;
    status: string;
    last_event_id: number;
    target_event_id: number;
    processed_rows: number;
    changed_rows: number;
    updated_at_ms: number;
  };
  hourly_aggregate?: {
    name: string;
    schema_version: number;
    status: string;
    coverage_event_id: number;
    target_event_id: number;
    updated_at_ms: number;
  };
  readiness: {
    migration_ready: boolean;
    hourly_aggregate_ready: boolean;
    archive_delete_enabled: boolean;
  };
  migration_coverage?: UsageMaintenanceCoverage;
  hourly_aggregate_coverage?: UsageMaintenanceCoverage;
  storage?: UsageMaintenanceStorage;
  compact_requires_stopped_server: boolean;
}

export interface CodexInspectionRun {
  id: number;
  triggerType: string;
  triggerKey?: string;
  status: string;
  startedAtMs: number;
  finishedAtMs?: number;
  totalFiles: number;
  probeSetCount: number;
  sampledCount: number;
  disabledCount: number;
  enabledCount: number;
  deleteCount: number;
  disableCount: number;
  enableCount: number;
  reauthCount: number;
  keepCount: number;
  error?: string;
  settings?: ManagerCodexInspectionConfig;
  createdAtMs: number;
  updatedAtMs: number;
  active?: boolean;
  cancellable?: boolean;
}

export interface CodexInspectionQuotaWindow {
  id: string;
  labelKey: string;
  labelParams?: Record<string, string | number>;
  usedPercent?: number | null;
  resetLabel?: string;
  resetAtMs?: number | null;
  resetAccuracy?: 'exact' | 'derived' | 'estimated' | 'unknown';
  limitWindowSeconds?: number | null;
  modelScope?: QuotaModelScope;
  providerWindowAliases?: string[];
}

export interface CodexInspectionResult {
  id: number;
  runId: number;
  accountKey: string;
  fileName: string;
  displayAccount: string;
  runtimeId?: string;
  accountSnapshot?: string;
  authIndex?: string;
  accountId?: string;
  provider: string;
  disabled: boolean;
  status?: string;
  state?: string;
  action: string;
  actionReason: string;
  actionStatus?: string;
  executedAction?: string;
  actionError?: string;
  statusCode?: number;
  usedPercent?: number;
  isQuota: boolean;
  autoRecoverEligible?: boolean;
  error?: string;
  planType?: string | null;
  quotaWindows?: CodexInspectionQuotaWindow[];
  quotaInventoryObserved?: boolean;
  errorKind?: string;
  errorDetail?: string;
  createdAtMs: number;
}

export interface CodexInspectionLog {
  id: number;
  runId: number;
  level: string;
  message: string;
  detail?: unknown;
  createdAtMs: number;
}

export interface CodexInspectionRunsResponse {
  items: CodexInspectionRun[];
}

export interface CodexInspectionRunDetail {
  run: CodexInspectionRun;
  results: CodexInspectionResult[];
  logs: CodexInspectionLog[];
}

export interface CodexInspectionActionOutcome {
  resultId?: number;
  accountKey?: string;
  fileName: string;
  displayAccount: string;
  action: string;
  status: string;
  success: boolean;
  error?: string;
}

export interface CodexInspectionActionsResponse {
  outcomes: CodexInspectionActionOutcome[];
  detail: CodexInspectionRunDetail;
}

export interface CodexInspectionActionOverride {
  resultId: number;
  action: 'delete';
}

export interface ModelPricesResponse {
  prices: Record<string, ModelPrice>;
  revision?: string;
}

export interface ModelPriceUsageStat {
  model: string;
  calls: number;
  requested_calls: number;
  resolved_calls: number;
}

export interface ModelPriceUsageSummaryResponse {
  sampled_events: number;
  total_events: number;
  truncated: boolean;
  models: ModelPriceUsageStat[];
}

export interface ModelPriceSyncCandidate {
  sourceModelId: string;
  score: number;
  reason: string;
  price: ModelPrice;
}

export interface ModelPriceSyncCandidateSet {
  model: string;
  candidates: ModelPriceSyncCandidate[];
}

export interface ModelPriceSyncSourceResult {
  source: string;
  models: number;
  skipped: number;
  error?: string;
}

export interface ModelPriceSyncOptions {
  includeRuntimeModels?: boolean;
}

export interface ModelPriceSyncRequest {
  models?: string[];
  includeRuntimeModels?: boolean;
}

export interface ModelPriceRuntimeModelsResponse {
  models: string[];
  unpricedModels: string[];
  count: number;
  unpricedCount: number;
}

export interface ModelPriceSyncResponse extends ModelPricesResponse {
  source?: string;
  sources?: string[];
  imported: number;
  skipped: number;
  matched?: Record<string, ModelPrice>;
  candidates?: ModelPriceSyncCandidateSet[];
  unmatched?: string[];
  preserved?: string[];
  proxyUsed?: boolean;
  sourceResults?: ModelPriceSyncSourceResult[];
  runtimeModelCount?: number;
  runtimeModelDiscoveryError?: string;
}

export interface ApiKeyAlias {
  apiKeyHash: string;
  alias: string;
  updatedAtMs?: number;
  apiKeyId?: string;
  maskedPreview?: string;
  origin?: string;
  lifecycle?: string;
}

export interface ApiKeyAliasesResponse {
  items: ApiKeyAlias[];
}

export type AccountActionType = 'delete' | 'reauth' | 'review' | string;
export type AccountActionStatus = 'pending' | 'ignored' | 'resolved' | 'deleted' | string;

export interface AccountActionCandidate {
  id: number;
  actionType: AccountActionType;
  status: AccountActionStatus;
  provider?: string;
  authFileName: string;
  authIndex?: string;
  accountSnapshot?: string;
  accountIdSnapshot?: string;
  authLabel?: string;
  reasonCode?: string;
  reason: string;
  autoDisableEligible?: boolean;
  autoDisabledAtMs?: number;
  evidence?: unknown;
  lastError?: string;
  firstSeenAtMs: number;
  lastSeenAtMs: number;
  hitCount: number;
  createdAtMs: number;
  updatedAtMs: number;
}

export interface AccountActionCandidatesResponse {
  items: AccountActionCandidate[];
  pendingCount: number;
}

export interface AccountActionCandidateResponse {
  item: AccountActionCandidate;
}

export interface UsageImportResponse {
  format?: string;
  added: number;
  skipped: number;
  total: number;
  failed: number;
  unsupported?: number;
  warnings?: string[];
}

export type UsageImportSessionStatus =
  | 'uploading'
  | 'ready'
  | 'processing'
  | 'completed'
  | 'failed'
  | 'cancelled';

export interface UsageImportSession {
  id: string;
  filename: string;
  status: UsageImportSessionStatus;
  size_bytes: number;
  received_bytes: number;
  chunk_size_bytes: number;
  created_at_ms: number;
  updated_at_ms: number;
  expires_at_ms: number;
  retryable?: boolean;
  error?: string;
  result?: UsageImportResponse;
}

export interface UsageImportSessionListOptions {
  status?: UsageImportSessionStatus;
  limit?: number;
  cursor?: string;
}

export interface UsageImportSessionList {
  sessions: UsageImportSession[];
  total: number;
  status_counts?: Partial<Record<UsageImportSessionStatus, number>>;
  next_cursor?: string;
  active_sessions: number;
  max_sessions: number;
  chunk_size_bytes: number;
  disk_quota_bytes: number;
  ttl_seconds: number;
}

export interface UsageExportResponse {
  blob: Blob;
  filename: string;
}

export interface DashboardSummaryWindow {
  today_start_ms: number;
  now_ms: number;
  rolling_30m_start_ms: number;
}

export interface DashboardTodaySummary {
  total_calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  reasoning_tokens: number;
  total_tokens: number;
  total_cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  average_latency_ms: number | null;
  zero_token_calls: number;
}

export interface DashboardRollingSummary {
  rpm: number;
  tpm: number;
  total_calls: number;
  total_tokens: number;
}

export interface DashboardTopModel {
  model: string;
  calls: number;
  tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  success_rate: number;
}

export interface DashboardTrafficPoint {
  bucket_ms: number;
  calls: number;
  tokens: number;
  success: number;
  failure: number;
  calls_share: number;
  tokens_share: number;
  failure_rate: number;
}

export interface DashboardHourlyActivityPoint {
  hour_index: number;
  bucket_ms: number;
  calls: number;
  tokens: number;
  intensity: number;
}

export interface DashboardTodayRequestHealthTimelinePoint {
  bucket_ms: number;
  calls: number;
  tokens: number;
  success: number;
  failure: number;
  success_rate: number;
  failure_rate: number;
  tone: 'future' | 'empty' | 'good' | 'warn' | 'bad' | string;
  intensity: number;
  future: boolean;
}

export interface DashboardTodayRequestHealthTimeline {
  from_ms: number;
  to_ms: number;
  bucket_ms: number;
  success_calls: number;
  failure_calls: number;
  total_calls: number;
  success_rate: number;
  points: DashboardTodayRequestHealthTimelinePoint[];
}

export interface DashboardTokenMixSegment {
  key: 'input' | 'output' | 'reasoning' | 'cached' | 'cache_read' | 'cache_creation' | string;
  tokens: number;
  share: number;
}

export interface DashboardModelCostRank {
  model: string;
  calls: number;
  tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  success_rate: number;
  cost_share: number;
}

export interface DashboardChannelHealth {
  auth_index: string;
  auth_label?: string;
  account?: string;
  channel?: string;
  source?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  calls: number;
  failures: number;
  failure_rate: number;
  success_rate: number;
  tokens: number;
  cost: number;
  average_latency_ms: number | null;
  tone: 'good' | 'warn' | 'bad' | string;
}

export interface DashboardFailureSource {
  source_hash: string;
  auth_index: string;
  auth_label?: string;
  account?: string;
  channel?: string;
  source?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  calls: number;
  failures: number;
  failure_rate: number;
  last_seen_ms: number;
  average_latency_ms: number | null;
  tone: 'good' | 'warn' | 'bad' | string;
}

export interface DashboardRecentFailure {
  timestamp_ms: number;
  model: string;
  api_key_hash: string;
  source_hash: string;
  auth_index: string;
  auth_label?: string;
  account?: string;
  channel?: string;
  api_key_alias?: string;
  api_key_masked?: string;
  api_key_origin?: string;
  source?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  endpoint: string;
  duration_ms: number | null;
  fail_status_code?: number | null;
  fail_summary?: string;
  response_metadata?: ResponseHeaderMetadata;
  header_quota_recover_at_ms?: number | null;
  header_quota_used_percent?: number | null;
  header_quota_plan_type?: string;
  header_error_kind?: string;
  header_error_code?: string;
  header_trace_id?: string;
}

export interface DashboardSummaryResponse {
  generated_at_ms: number;
  window: DashboardSummaryWindow;
  today: DashboardTodaySummary;
  rolling_30m: DashboardRollingSummary;
  top_models_today: DashboardTopModel[];
  model_cost_rank?: DashboardModelCostRank[];
  traffic_timeline?: DashboardTrafficPoint[];
  hourly_activity?: DashboardHourlyActivityPoint[];
  today_request_health_timeline?: DashboardTodayRequestHealthTimeline;
  token_mix?: DashboardTokenMixSegment[];
  channel_health?: DashboardChannelHealth[];
  failure_sources?: DashboardFailureSource[];
  recent_failures: DashboardRecentFailure[];
}

export interface DashboardSummaryParams {
  todayStartMs: number;
  nowMs?: number;
  topModels?: number;
  recentFailures?: number;
}

export interface MonitoringAnalyticsFilters {
  models?: string[];
  providers?: string[];
  accounts?: string[];
  credential_ids?: string[];
  auth_files?: string[];
  auth_indices?: string[];
  api_key_hashes?: string[];
  source_hashes?: string[];
  project_ids?: string[];
  request_types?: string[];
  client_category?: string;
  fail_code?: string;
  header_error_kinds?: string[];
  header_error_codes?: string[];
  header_quota_plans?: string[];
  header_trace_ids?: string[];
  include_failed?: boolean;
  failed_only?: boolean;
  min_latency_ms?: number;
  cache_status?: string;
}

export interface MonitoringAnalyticsEventsPageRequest {
  limit?: number;
  before_ms?: number | null;
  before_id?: number | null;
}

export interface MonitoringAnalyticsDrilldownPreviewRequest {
  from_ms: number;
  to_ms: number;
  limit?: number;
}

export interface MonitoringAnalyticsInclude {
  summary?: boolean;
  summary_profile?: 'full' | 'compact';
  summary_percentiles?: boolean;
  summary_comparison?: boolean;
  timeline?: boolean;
  hourly_distribution?: boolean;
  model_share?: boolean;
  channel_share?: boolean;
  provider_stats?: boolean;
  model_stats?: boolean;
  failure_sources?: boolean;
  account_stats?: boolean;
  credential_stats?: boolean;
  credential_timeline?: boolean;
  api_key_timeline?: boolean;
  api_key_stats?: boolean;
  filter_options?: boolean;
  filter_selectors?: boolean;
  heatmap?: boolean;
  anomaly_points?: boolean;
  task_buckets?: boolean;
  recent_failures?: number;
  events_page?: MonitoringAnalyticsEventsPageRequest;
  drilldown_preview?: MonitoringAnalyticsDrilldownPreviewRequest;
  granularity?: 'hour' | 'day' | string;
}

export interface MonitoringAnalyticsRequest {
  from_ms: number;
  to_ms: number;
  now_ms?: number;
  time_zone?: string;
  search_query?: string;
  search_api_key_hash?: string;
  filters?: MonitoringAnalyticsFilters;
  include?: MonitoringAnalyticsInclude;
}

export interface MonitoringAccountHistoryTarget {
  row_key: string;
  account_key?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_file_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  auth_index?: string;
  source?: string;
}

export interface MonitoringAccountHistoryRequest {
  accounts: MonitoringAccountHistoryTarget[];
  catch_up?: boolean;
}

export interface MonitoringAccountHistoryCheckpoint {
  last_event_id: number;
  latest_id: number;
  pending: boolean;
  processed: number;
}

export interface MonitoringAccountLatestRequest {
  timestamp_ms: number;
  failed: boolean;
  fail_status_code?: number | null;
  fail_summary?: string;
  header_error_kind?: string;
  header_error_code?: string;
  header_trace_id?: string;
}

export interface MonitoringAccountRecentBucket {
  time: string;
  bucket_start_ms?: number;
  success: number;
  failed: number;
}

export interface MonitoringAccountHistoryItem {
  row_key: string;
  account_key: string;
  generated_at_ms?: number;
  matched: boolean;
  total_requests: number;
  success_calls: number;
  failure_calls: number;
  total_tokens: number;
  total_cost: number | null;
  success_rate: number | null;
  first_seen_ms: number | null;
  last_seen_ms: number | null;
  latest_request?: MonitoringAccountLatestRequest | null;
  recent_requests?: MonitoringAccountLatestRequest[];
  recent_buckets?: MonitoringAccountRecentBucket[];
  sync_status: 'ready' | 'pending' | 'empty' | string;
}

export interface MonitoringAccountHistoryResponse {
  generated_at_ms: number;
  checkpoint: MonitoringAccountHistoryCheckpoint;
  items: MonitoringAccountHistoryItem[];
}

export interface MonitoringAccountWindowUsageTarget {
  request_key?: string;
  row_key: string;
  window_key?: string;
  provider_window_id?: string;
  period?: 'current' | 'previous' | 'previous_equal_range';
  from_ms: number;
  to_ms: number;
  model_scope?: MonitoringAccountWindowModelScope;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_file_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  auth_index?: string;
  source?: string;
}

export interface MonitoringAccountWindowModelScope {
  kind: 'all' | 'family' | 'models' | 'product' | 'feature';
  key?: string;
  models?: string[];
  complete?: boolean;
}

export interface MonitoringAccountWindowUsageRequest {
  windows: MonitoringAccountWindowUsageTarget[];
}

export interface MonitoringAccountWindowUsageItem {
  request_key?: string;
  row_key: string;
  window_key?: string;
  provider_window_id?: string;
  period?: 'current' | 'previous' | 'previous_equal_range';
  from_ms: number;
  to_ms: number;
  matched: boolean;
  total_requests: number;
  success_calls: number;
  failure_calls: number;
  total_tokens: number;
  total_cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  success_rate: number | null;
  last_seen_ms: number | null;
  sync_status: 'ready' | 'empty' | string;
  scope_match_status?: 'complete' | 'partial' | 'unmatched' | string;
  unmatched_requests?: number;
  coverage_incomplete?: boolean;
}

export interface MonitoringAccountWindowUsageResponse {
  generated_at_ms: number;
  items: MonitoringAccountWindowUsageItem[];
}

export type AccountQuotaSnapshotWindowMode =
  | 'fixed'
  | 'calendar'
  | 'rolling'
  | 'non_window'
  | 'unknown';
export type AccountQuotaSnapshotSource =
  | 'api_query'
  | 'response_header'
  | 'response_body'
  | 'inspection';
export type AccountQuotaSnapshotBoundaryAccuracy = 'exact' | 'derived' | 'estimated' | 'unknown';
export type AccountQuotaSnapshotInventoryMode = 'complete' | 'partial' | 'delta';

export interface AccountQuotaSnapshotTarget {
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_file_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  auth_index?: string;
  source?: string;
}

export interface AccountQuotaSnapshotResetCredit {
  id: string;
  expires_at_ms: number;
}

export interface AccountQuotaSnapshotObservationInput {
  source: AccountQuotaSnapshotSource;
  source_observation_id?: string;
  observed_at_ms?: number;
  inventory_scope_key: string;
  inventory_mode: AccountQuotaSnapshotInventoryMode;
}

export interface AccountQuotaSnapshotRemovedWindowInput {
  provider_window_id: string;
  window_kind?: string;
  model_scope_kind?: MonitoringAccountWindowModelScope['kind'];
  model_scope_key?: string;
  model_ids?: string[];
}

export interface AccountQuotaSnapshotWindowInput {
  provider_window_id: string;
  provider_window_aliases?: string[];
  window_label?: string;
  description?: string;
  window_kind: string;
  window_mode: AccountQuotaSnapshotWindowMode;
  model_scope_kind: MonitoringAccountWindowModelScope['kind'];
  model_scope_key?: string;
  model_ids?: string[];
  source: AccountQuotaSnapshotSource;
  source_observation_id?: string;
  observed_at_ms: number;
  boundary_accuracy: AccountQuotaSnapshotBoundaryAccuracy;
  cycle_start_ms?: number;
  cycle_end_ms?: number;
  duration_seconds?: number;
  used_percent?: number;
  remaining_percent?: number;
  used_value?: number;
  limit_value?: number;
  quota_unit?: string;
  reset_credits_available?: number;
  reset_credits?: AccountQuotaSnapshotResetCredit[];
  plan_type?: string;
  relationship_kind?: string;
  container_provider_window_id?: string;
}

export interface AccountQuotaSnapshotWriteEntry {
  row_key?: string;
  provider: string;
  account: AccountQuotaSnapshotTarget;
  observation?: AccountQuotaSnapshotObservationInput;
  windows: AccountQuotaSnapshotWindowInput[];
  removed_windows?: AccountQuotaSnapshotRemovedWindowInput[];
}

export interface AccountQuotaSnapshotWriteResponse {
  observed_at_ms: number;
  items: Array<{
    row_key?: string;
    account_key: string;
    provider: string;
    inserted_count: number;
  }>;
}

export interface AccountQuotaSnapshotCycle {
  id: number;
  activation_id: number;
  state: string;
  scheduled_start_ms?: number;
  scheduled_end_ms?: number;
  actual_start_ms: number;
  actual_end_ms?: number;
  duration_seconds?: number;
  boundary_accuracy: AccountQuotaSnapshotBoundaryAccuracy;
  end_reason?: string;
  parent_cycle_id?: number;
  forecast_eligible: boolean;
  history_only?: boolean;
}

export type AccountQuotaSnapshotForecastTransitionKind =
  | 'scheduled'
  | 'early_reset'
  | 'quota_refill'
  | 'counter_discontinuity'
  | 'counter_correction'
  | 'provisional';

export type AccountQuotaSnapshotPreviousPeriodEndReason =
  | 'scheduled'
  | 'early_reset'
  | 'provider_reset';

export interface AccountQuotaSnapshotAccountingPreviousPeriod {
  start_ms: number;
  end_ms: number;
  scheduled_start_ms?: number;
  scheduled_end_ms?: number;
  end_reason: AccountQuotaSnapshotPreviousPeriodEndReason;
  boundary_accuracy: Extract<AccountQuotaSnapshotBoundaryAccuracy, 'exact' | 'derived'>;
  refill_count: number;
}

export interface AccountQuotaSnapshotAccountingCycle {
  start_ms: number;
  end_ms: number;
  refill_count: number;
  complete: boolean;
  last_refill_at_ms?: number;
  previous_start_ms?: number;
  previous_end_ms?: number;
  previous_period?: AccountQuotaSnapshotAccountingPreviousPeriod;
}

export interface AccountQuotaSnapshotForecastSegment {
  start_ms: number;
  baseline_observed_at_ms: number;
  baseline_used_percent: number;
  observed_at_ms: number;
  used_percent: number;
  transition_kind: AccountQuotaSnapshotForecastTransitionKind;
  eligible: boolean;
  reason?: string;
}

export interface AccountQuotaSnapshotWindow extends AccountQuotaSnapshotWindowInput {
  inventory_scope_key?: string;
  stale: boolean;
  field_sources?: Record<string, { source: AccountQuotaSnapshotSource; observed_at_ms: number }>;
  logical_window_id?: number;
  activation_generation?: number;
  availability?: string;
  first_seen_at_ms?: number;
  last_seen_at_ms?: number;
  missing_since_ms?: number;
  deactivated_at_ms?: number;
  current_cycle?: AccountQuotaSnapshotCycle;
  previous_cycle?: AccountQuotaSnapshotCycle;
  accounting_cycle?: AccountQuotaSnapshotAccountingCycle;
  forecast_segment?: AccountQuotaSnapshotForecastSegment;
}

export interface AccountQuotaSnapshotQueryAccount {
  row_key: string;
  provider: string;
  account: AccountQuotaSnapshotTarget;
}

export interface AccountQuotaSnapshotQueryResponse {
  generated_at_ms: number;
  items: Array<{
    row_key: string;
    account_key: string;
    provider: string;
    windows: AccountQuotaSnapshotWindow[];
  }>;
}

export interface MonitoringAnalyticsSummary {
  total_calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  cache_hit_rate?: number;
  reasoning_tokens: number;
  total_tokens: number;
  total_cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  average_cost_per_call?: number;
  average_latency_ms: number | null;
  p95_latency_ms?: number | null;
  p95_ttft_ms?: number | null;
  zero_token_calls: number;
  rpm_30m: number;
  tpm_30m: number;
  avg_daily_requests: number;
  avg_daily_tokens: number;
  approx_tasks: number;
  approx_task_failures: number;
  approx_task_success_rate: number;
  zero_token_models: string[];
}

export interface MonitoringAnalyticsSummaryComparison {
  from_ms: number;
  to_ms: number;
  total_calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  total_tokens: number;
  total_cost: number;
}

export interface MonitoringAnalyticsTimelinePoint {
  bucket_ms: number;
  bucket_end_ms?: number;
  label: string;
  calls: number;
  tokens: number;
  success: number;
  failure: number;
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  cache_read_tokens?: number;
  cache_creation_tokens?: number;
  cache_hit_rate?: number;
  reasoning_tokens?: number;
  total_tokens?: number;
  cost?: number;
  average_latency_ms?: number | null;
  p95_latency_ms?: number | null;
  p95_ttft_ms?: number | null;
  success_rate?: number;
  failure_rate?: number;
}

export interface MonitoringAnalyticsHourlyPoint {
  hour: number;
  calls: number;
  tokens: number;
}

export interface MonitoringAnalyticsHeatmapContributor {
  key: string;
  label?: string;
  calls: number;
  success: number;
  failure: number;
  tokens: number;
  cost: number;
  failure_rate: number;
  share: number;
}

export interface MonitoringAnalyticsHeatmapPoint {
  weekday: number;
  hour: number;
  calls: number;
  success: number;
  failure: number;
  tokens: number;
  cost: number;
  failure_rate: number;
  priced_calls?: number;
  model_contributors?: MonitoringAnalyticsHeatmapContributor[];
  api_key_contributors?: MonitoringAnalyticsHeatmapContributor[];
  provider_contributors?: MonitoringAnalyticsHeatmapContributor[];
}

export type MonitoringAnalyticsAnomalySeverity = 'low' | 'medium' | 'high' | string;

export interface MonitoringAnalyticsAnomalyPoint {
  bucket_ms: number;
  bucket_end_ms: number;
  label: string;
  severity: MonitoringAnalyticsAnomalySeverity;
  metric_keys: string[];
  calls: number;
  total_tokens: number;
  cost: number;
  failure_rate: number;
  request_change: number;
  cost_change: number;
  tokens_per_request_change: number;
  cache_hit_rate_change: number;
  failure_rate_change: number;
  latency_p95_change: number;
}

export interface MonitoringAnalyticsModelShareRow {
  model: string;
  calls: number;
  tokens: number;
  cost: number;
}

export interface MonitoringAnalyticsModelStat {
  model: string;
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  cache_hit_tokens?: number;
  cache_hit_input_tokens?: number;
  cache_hit_rate?: number;
  total_tokens: number;
  cost: number;
}

export interface MonitoringAnalyticsChannelShareRow {
  auth_index: string;
  source?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  calls: number;
  success: number;
  failure: number;
  tokens: number;
  cost: number;
  average_latency_ms: number | null;
}

export interface MonitoringAnalyticsProviderStatRow {
  provider: string;
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  cache_hit_tokens?: number;
  cache_hit_input_tokens?: number;
  cache_hit_rate?: number;
  total_tokens: number;
  cost: number;
  average_latency_ms: number | null;
  latency_samples?: number;
  last_seen_ms?: number;
  models?: MonitoringAnalyticsAccountModelStatRow[];
}

export interface MonitoringAnalyticsFailureSourceRow {
  source?: string;
  source_hash: string;
  auth_index: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  calls: number;
  failure: number;
  last_seen_ms: number;
  average_latency_ms: number | null;
}

export interface MonitoringAnalyticsAccountModelStatRow {
  model: string;
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  cache_hit_tokens?: number;
  cache_hit_input_tokens?: number;
  cache_hit_rate?: number;
  total_tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  last_seen_ms: number;
}

export interface MonitoringAnalyticsAccountStatRow {
  id: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_indices?: string[];
  sources?: string[];
  source_hashes?: string[];
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  total_tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  average_latency_ms: number | null;
  last_seen_ms: number;
  models?: MonitoringAnalyticsAccountModelStatRow[];
}

export interface MonitoringAnalyticsCredentialStatRow {
  id: string;
  auth_file_snapshot?: string;
  auth_index?: string;
  source?: string;
  source_hash?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  total_tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  average_latency_ms: number | null;
  last_seen_ms: number;
  models?: MonitoringAnalyticsAccountModelStatRow[];
}

export interface MonitoringAnalyticsCredentialTimelinePoint {
  id: string;
  label?: string;
  auth_file_snapshot?: string;
  auth_index?: string;
  source?: string;
  source_hash?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  bucket_ms: number;
  bucket_label?: string;
  calls: number;
  tokens: number;
  success: number;
  failure: number;
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  cache_read_tokens?: number;
  cache_creation_tokens?: number;
  reasoning_tokens?: number;
  total_tokens?: number;
  cost?: number;
  average_latency_ms?: number | null;
  success_rate?: number;
  failure_rate?: number;
}

export interface MonitoringAnalyticsApiKeyTimelinePoint {
  api_key_hash: string;
  bucket_ms: number;
  bucket_label?: string;
  calls: number;
  tokens: number;
  success: number;
  failure: number;
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  cache_read_tokens?: number;
  cache_creation_tokens?: number;
  reasoning_tokens?: number;
  total_tokens?: number;
  cost?: number;
  average_latency_ms?: number | null;
  success_rate?: number;
  failure_rate?: number;
}

export interface MonitoringAnalyticsApiKeyStatRow {
  id: string;
  api_key_hash: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_indices?: string[];
  sources?: string[];
  source_hashes?: string[];
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  total_tokens: number;
  cost: number;
  pricing_unavailable?: boolean;
  pricing_partial?: boolean;
  average_latency_ms: number | null;
  last_seen_ms: number;
  models?: MonitoringAnalyticsAccountModelStatRow[];
  contexts?: MonitoringAnalyticsApiKeyContextRow[];
}

export interface MonitoringAnalyticsApiKeyContextRow {
  id: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_index?: string;
  source?: string;
  source_hash?: string;
  calls: number;
  success_calls: number;
  failure_calls: number;
  success_rate: number;
  failure_rate: number;
  total_tokens: number;
  cost: number;
  average_latency_ms?: number | null;
  last_seen_ms: number;
}

export interface MonitoringAnalyticsFilterOptions {
  account_stats?: MonitoringAnalyticsAccountStatRow[];
  api_key_stats?: MonitoringAnalyticsApiKeyStatRow[];
  channel_share?: MonitoringAnalyticsChannelShareRow[];
  model_stats?: MonitoringAnalyticsModelStat[];
  models?: string[];
  api_key_hashes?: string[];
  providers?: string[];
  auth_files?: string[];
  accounts?: string[];
  account_count?: number;
  api_key_count?: number;
  project_ids?: string[];
  request_types?: string[];
  header_error_kinds?: string[];
  header_error_codes?: string[];
  header_quota_plans?: string[];
  header_trace_ids?: string[];
}

export interface MonitoringAnalyticsTaskBucketRow {
  bucket_key: string;
  total: number;
  success: number;
  failure: number;
  first_ms: number;
  last_ms: number;
  source: string;
  source_hash: string;
  auth_index: string;
  models: string[];
  endpoints: string[];
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  total_tokens: number;
  average_latency_ms: number | null;
  max_latency_ms: number | null;
}

export interface ResponseHeaderQuotaWindow {
  used_percent?: number;
  reset_at_ms?: number;
  reset_after_seconds?: number;
  window_minutes?: number;
}

export interface ResponseHeaderQuotaMetadata {
  plan_type?: string;
  active_limit?: string;
  rate_limit_reached_type?: string;
  summary_window_kind?: string;
  summary_window_source?: string;
  reached_window_kind?: string;
  reached_window_source?: string;
  credits_balance?: string;
  credits_has_credits?: boolean;
  credits_unlimited?: boolean;
  primary_over_secondary_limit_percent?: number;
  primary?: ResponseHeaderQuotaWindow;
  secondary?: ResponseHeaderQuotaWindow;
  recover_at_ms?: number;
  used_percent?: number;
}

export interface ResponseHeaderErrorMetadata {
  kind?: string;
  code?: string;
  authorization_error?: string;
  ide_error_code?: string;
  ide_root_error_code?: string;
  retry_after_seconds?: number;
  retry_after_recover_at_ms?: number;
  rate_limit_bypass?: string;
  should_retry?: boolean;
}

export interface ResponseHeaderTraceMetadata {
  primary_trace_id?: string;
  openai_request_id?: string;
  anthropic_request_id?: string;
  request_id?: string;
  oneapi_request_id?: string;
  cf_ray?: string;
  eagle_id?: string;
  cloud_ai_companion_trace_id?: string;
  client_request_id?: string;
  zeabur_request_id?: string;
  traceparent?: string;
}

export interface ResponseHeaderRoutingMetadata {
  openai_proxy_wasm?: string;
  models_etag?: string;
  new_api_version?: string;
  server?: string;
  via?: string;
  cf_cache_status?: string;
  site_cache_status?: string;
  served_by?: string;
  mife_upstream_status?: string;
}

export interface ResponseHeaderResponseMetadata {
  content_type?: string;
  content_length?: number;
  content_disposition?: string;
  server_timing?: string;
}

export interface ResponseHeaderProviderMetadata {
  antigravity_trace_id?: string;
  antigravity_server_timing?: string;
  mife_upstream_status?: string;
  oneapi_request_id?: string;
  cloudflare_ray?: string;
  cloudflare_cache_status?: string;
}

export interface ResponseHeaderRateLimitBucket {
  limit?: number;
  remaining?: number;
}

export interface ResponseHeaderRateLimitMetadata {
  requests?: ResponseHeaderRateLimitBucket;
  tokens?: ResponseHeaderRateLimitBucket;
}

export interface ResponseHeaderDataPolicyMetadata {
  retention_mode?: string;
  zero_retention?: boolean;
}

export interface ProviderUsageMetadata {
  provider?: string;
  kind?: string;
  state?: string;
  code?: string;
  model?: string;
  unit?: string;
  actual?: number;
  limit?: number;
  remaining?: number;
  overage?: number;
  window_kind?: string;
  observed_at_ms?: number;
  recover_at_ms?: number;
  recover_at_estimated?: boolean;
  source?: string;
}

export interface ClaudeResponseHeaderQuotaWindow {
  used_percent?: number;
  reset_at_ms?: number;
  status?: string;
}

export interface ClaudeResponseHeaderQuotaMetadata {
  five_hour?: ClaudeResponseHeaderQuotaWindow;
  seven_day?: ClaudeResponseHeaderQuotaWindow;
  unified_status?: string;
  unified_reset_at_ms?: number;
  representative_claim?: string;
  overage_status?: string;
  overage_disabled_reason?: string;
  overage_reset_at_ms?: number;
  seven_day_oi_status?: string;
  seven_day_oi_reset_at_ms?: number;
}

export interface ResponseHeaderMetadata {
  quota?: ResponseHeaderQuotaMetadata;
  claude_quota?: ClaudeResponseHeaderQuotaMetadata;
  errors?: ResponseHeaderErrorMetadata;
  trace?: ResponseHeaderTraceMetadata;
  routing?: ResponseHeaderRoutingMetadata;
  response?: ResponseHeaderResponseMetadata;
  providers?: ResponseHeaderProviderMetadata;
  rate_limit?: ResponseHeaderRateLimitMetadata;
  data_policy?: ResponseHeaderDataPolicyMetadata;
  provider_usage?: ProviderUsageMetadata;
}

export interface UsageHeaderSnapshot {
  event_hash: string;
  timestamp_ms: number;
  model?: string;
  analytics_model?: string;
  requested_model?: string;
  resolved_model?: string;
  auth_file_snapshot?: string;
  auth_index?: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  source?: string;
  source_hash?: string;
  response_metadata?: ResponseHeaderMetadata;
  header_quota_recover_at_ms?: number | null;
  header_quota_used_percent?: number | null;
  header_quota_plan_type?: string;
  header_error_kind?: string;
  header_error_code?: string;
  header_trace_id?: string;
}

export interface UsageHeaderSnapshotsResponse {
  generated_at_ms: number;
  from_ms: number;
  to_ms: number;
  items: UsageHeaderSnapshot[];
}

export interface MonitoringAnalyticsRecentFailure {
  timestamp_ms: number;
  model: string;
  api_key_hash: string;
  source?: string;
  source_hash: string;
  auth_index: string;
  account_snapshot?: string;
  auth_label_snapshot?: string;
  auth_provider_snapshot?: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  endpoint: string;
  duration_ms: number | null;
  fail_status_code?: number | null;
  fail_summary?: string;
  response_metadata?: ResponseHeaderMetadata;
  header_quota_recover_at_ms?: number | null;
  header_quota_used_percent?: number | null;
  header_quota_plan_type?: string;
  header_error_kind?: string;
  header_error_code?: string;
  header_trace_id?: string;
}

export interface MonitoringAnalyticsEventRow {
  request_id?: string;
  event_hash: string;
  timestamp_ms: number;
  model: string;
  analytics_model?: string;
  requested_model?: string;
  endpoint: string;
  method: string;
  path: string;
  client_category?: string;
  fail_code?: string;
  client_ip?: string;
  x_forwarded_for?: string;
  user_agent?: string;
  auth_index: string;
  source: string;
  source_hash: string;
  api_key_hash: string;
  account_snapshot: string;
  auth_label_snapshot: string;
  auth_file_snapshot?: string;
  auth_provider_snapshot: string;
  auth_account_id_snapshot?: string;
  auth_project_id_snapshot?: string;
  resolved_model?: string;
  response_model?: string;
  reasoning_effort?: string;
  service_tier?: string;
  executor_type?: string;
  auth_type?: string;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  reasoning_tokens: number;
  total_tokens: number;
  latency_ms: number | null;
  ttft_ms?: number | null;
  failed: boolean;
  fail_status_code?: number | null;
  fail_summary?: string;
  response_metadata?: ResponseHeaderMetadata;
  header_quota_recover_at_ms?: number | null;
  header_quota_used_percent?: number | null;
  header_quota_plan_type?: string;
  header_error_kind?: string;
  header_error_code?: string;
  header_trace_id?: string;
}

export interface MonitoringAnalyticsEventsResponse {
  items: MonitoringAnalyticsEventRow[];
  next_before_ms: number;
  next_before_id?: number;
  has_more: boolean;
  total_count?: number;
}

export interface MonitoringAnalyticsCoverageIncompleteDay {
  day: string;
  reason: string;
}

export interface MonitoringAnalyticsCoverageRange {
  scope: 'rolling_30m' | 'drilldown_preview' | string;
  from_ms: number;
  to_ms: number;
  raw_event_count?: number;
  raw_deleted_event_count: number;
  min_deleted_timestamp_ms?: number;
  max_deleted_timestamp_ms?: number;
  incomplete?: boolean;
  incomplete_days?: MonitoringAnalyticsCoverageIncompleteDay[];
}

export interface MonitoringAnalyticsCoverage {
  scope: 'time_range' | string;
  mode: 'raw' | 'mixed' | 'aggregate_only' | string;
  raw_complete: boolean;
  core_aggregate_used: boolean;
  raw_event_count?: number;
  raw_deleted_event_count: number;
  min_deleted_timestamp_ms: number;
  max_deleted_timestamp_ms: number;
  comparison_raw_event_count?: number;
  comparison_raw_deleted_event_count?: number;
  comparison_min_deleted_timestamp_ms?: number;
  comparison_max_deleted_timestamp_ms?: number;
  comparison_incomplete?: boolean;
  comparison_incomplete_days?: MonitoringAnalyticsCoverageIncompleteDay[];
  auxiliary_ranges?: MonitoringAnalyticsCoverageRange[];
  incomplete?: boolean;
  incomplete_days?: MonitoringAnalyticsCoverageIncompleteDay[];
  fidelity_limitations: string[];
  pricing_unavailable?: boolean;
  pricing_degraded_reason?: string;
  pricing_degraded_detail?: string;
  pricing_affected_from_ms?: number;
  pricing_affected_to_ms?: number;
  pricing_affected_models?: string[];
  comparison_pricing_unavailable?: boolean;
  comparison_degraded_reason?: string;
  comparison_degraded_detail?: string;
  comparison_affected_from_ms?: number;
  comparison_affected_to_ms?: number;
}

export interface MonitoringLineageScopeAliases {
  auth_indices?: string[];
  auth_files?: string[];
  revision?: string;
}

export interface MonitoringAnalyticsResponse {
  generated_at_ms: number;
  granularity: 'hour' | 'day' | string;
  first_stored_ms?: number | null;
  coverage?: MonitoringAnalyticsCoverage;
  lineage_scope_aliases?: MonitoringLineageScopeAliases;
  summary?: MonitoringAnalyticsSummary;
  summary_comparison?: MonitoringAnalyticsSummaryComparison;
  timeline?: MonitoringAnalyticsTimelinePoint[];
  hourly_distribution?: MonitoringAnalyticsHourlyPoint[];
  heatmap?: MonitoringAnalyticsHeatmapPoint[];
  anomaly_points?: MonitoringAnalyticsAnomalyPoint[];
  model_share?: MonitoringAnalyticsModelShareRow[];
  model_stats?: MonitoringAnalyticsModelStat[];
  channel_share?: MonitoringAnalyticsChannelShareRow[];
  provider_stats?: MonitoringAnalyticsProviderStatRow[];
  failure_sources?: MonitoringAnalyticsFailureSourceRow[];
  account_stats?: MonitoringAnalyticsAccountStatRow[];
  credential_stats?: MonitoringAnalyticsCredentialStatRow[];
  credential_timeline?: MonitoringAnalyticsCredentialTimelinePoint[];
  api_key_timeline?: MonitoringAnalyticsApiKeyTimelinePoint[];
  api_key_stats?: MonitoringAnalyticsApiKeyStatRow[];
  filter_options?: MonitoringAnalyticsFilterOptions;
  task_buckets?: MonitoringAnalyticsTaskBucketRow[];
  recent_failures?: MonitoringAnalyticsRecentFailure[];
  events?: MonitoringAnalyticsEventsResponse;
  drilldown_preview?: MonitoringAnalyticsEventsResponse;
}

export type AnalyticsCubeGranularity = 'auto' | 'hour' | 'day' | 'week';

export type AnalyticsCubeCompareMode =
  | 'previous_span'
  | 'same_time_previous_day'
  | 'same_time_previous_week';

export interface AnalyticsCubeRequest {
  from_ms: number;
  to_ms: number;
  timezone?: string;
  granularity?: AnalyticsCubeGranularity;
  compare_mode?: AnalyticsCubeCompareMode;
  include_comparison?: boolean;
  search_query?: string;
  search_api_key_hash?: string;
  filters?: MonitoringAnalyticsFilters;
}

export type AnalyticsComparisonKind = 'normal' | 'new' | 'noise' | 'unavailable';

export interface AnalyticsComparisonMetric {
  current: number;
  previous: number;
  baseline: number;
  delta: number;
  delta_pct: number | null;
  kind: AnalyticsComparisonKind;
}

export interface AnalyticsCubeWindow {
  from_ms: number;
  to_ms: number;
  timezone: string;
  requested_granularity: AnalyticsCubeGranularity;
  granularity: 'hour' | 'day' | 'week';
  coarsened: boolean;
  first_stored_ms?: number | null;
}

export interface AnalyticsCubePricing {
  pricing_unavailable: boolean;
  priced_requests: number;
  total_requests: number;
  priced_ratio: number;
  historical_banding_partial: boolean;
  degraded_reason?: string;
}

export interface AnalyticsCubeComparisonSeriesPoint {
  offset_index: number;
  bucket_ms: number;
  calls: number;
  total_tokens: number;
  cost_usd: number;
  priced_calls?: number;
  avg_latency_ms: number | null;
}

export interface AnalyticsCubeComparison {
  compare_mode?: AnalyticsCubeCompareMode;
  window: AnalyticsCubeWindow;
  coverage: MonitoringAnalyticsCoverage;
  pricing: AnalyticsCubePricing;
  baseline_mode: 'robust' | 'raw' | 'unavailable';
  active_buckets: number;
  metrics: {
    cost_usd: AnalyticsComparisonMetric;
    total_tokens: AnalyticsComparisonMetric;
    calls: AnalyticsComparisonMetric;
    avg_latency_ms: AnalyticsComparisonMetric;
  };
  series: AnalyticsCubeComparisonSeriesPoint[];
}

export interface AnalyticsCubeResponse {
  generated_at_ms: number;
  source: 'cube' | 'raw';
  window: AnalyticsCubeWindow;
  coverage: MonitoringAnalyticsCoverage;
  pricing: AnalyticsCubePricing;
  dims: {
    models: string[];
    providers: string[];
    api_keys: string[];
    credentials: string[];
  };
  columns: readonly string[];
  rows: number[][];
  comparison?: AnalyticsCubeComparison | null;
}

export interface AnalyticsClientsRequest {
  from_ms: number;
  to_ms: number;
  search_query?: string;
  search_api_key_hash?: string;
  filters?: MonitoringAnalyticsFilters;
}

export interface AnalyticsClientCategoryRow {
  category: string;
  calls: number;
  failed_calls: number;
  success_rate: number;
  total_tokens: number;
  avg_latency_ms: number | null;
  share_pct: number;
  raw_prefixes?: string[];
}

export interface AnalyticsClientsResponse {
  generated_at_ms: number;
  coverage: {
    fact_requests: number;
    retained_requests: number;
    retention_start_ms: number | null;
    is_truncated_by_retention: boolean;
    analytics_coverage?: MonitoringAnalyticsCoverage;
  };
  categories: AnalyticsClientCategoryRow[];
}

export interface AnalyticsTelemetryRequest {
  from_ms: number;
  to_ms: number;
  timezone?: string;
  granularity?: 'auto' | 'hour' | 'day';
  tps_mode?: AnalyticsTpsMode;
  dimension?: AnalyticsTelemetryDimension;
  search_query?: string;
  search_api_key_hash?: string;
  filters?: MonitoringAnalyticsFilters;
}

export interface AnalyticsDistributionStats {
  samples: number;
  sampled: boolean;
  avg: number | null;
  p50: number | null;
  p95: number | null;
}

export interface AnalyticsTelemetryBucket {
  bucket_ms: number;
  calls: number;
  failed_calls: number;
  latency_p50_ms: number | null;
  latency_p95_ms: number | null;
  ttft_p50_ms: number | null;
  ttft_p95_ms: number | null;
  tps_p50: number | null;
  tps_p95: number | null;
  rate_limit_429: number;
  upstream_5xx: number;
  stream_truncated: number;
  force_cooldown: number;
  other_failed: number;
  client_canceled_499?: number;
}

export interface AnalyticsTelemetryDimensionRow {
  key: string;
  secondary_key?: string;
  calls: number;
  failed_calls: number;
  success_rate: number;
  latency: AnalyticsDistributionStats;
  ttft: AnalyticsDistributionStats;
  tps: AnalyticsDistributionStats;
}

export interface AnalyticsTelemetryScatterPoint {
  timestamp_ms: number;
  ttft_ms: number;
  latency_ms: number;
  tps: number | null;
  model: string;
  provider: string;
  failed: boolean;
}

export interface AnalyticsTelemetryMover {
  key: string;
  dimension: AnalyticsTelemetryDimension;
  current_calls: number;
  previous_calls: number;
  baseline_calls: number;
  delta_calls: number;
  delta_pct: number | null;
  z_score: number | null;
  direction: 'riser' | 'faller';
  kind: 'normal' | 'new' | 'silent';
}

export interface AnalyticsFailureGroup {
  model: string;
  provider: string;
  credential: string;
  calls: number;
  share_pct: number;
  latest_timestamp_ms: number;
  status_code_counts: Record<string, number>;
  fail_code_counts: Record<string, number>;
  sample_summary?: string;
}

export interface AnalyticsSubstitutionPair {
  requested_model: string;
  response_model: string;
  resolved_model: string;
  calls: number;
  share_pct: number;
  matches_resolved: boolean;
  is_variant_suffix?: boolean;
}

export interface AnalyticsTelemetryResponse {
  generated_at_ms: number;
  tps_mode: AnalyticsTpsMode;
  dimension: AnalyticsTelemetryDimension;
  window: AnalyticsCubeWindow;
  coverage: {
    fact_requests: number;
    retained_requests: number;
    retention_start_ms: number | null;
    is_truncated_by_retention: boolean;
    missing_response_model_calls: number;
    analytics_coverage?: MonitoringAnalyticsCoverage;
  };
  summary: {
    total_calls: number;
    failed_calls: number;
    success_rate: number;
    latency: AnalyticsDistributionStats;
    ttft: AnalyticsDistributionStats;
    tps: AnalyticsDistributionStats;
  };
  buckets: AnalyticsTelemetryBucket[];
  by_dimension: AnalyticsTelemetryDimensionRow[];
  model_provider_matrix: AnalyticsTelemetryDimensionRow[];
  scatter: AnalyticsTelemetryScatterPoint[];
  movers: {
    risers: AnalyticsTelemetryMover[];
    fallers: AnalyticsTelemetryMover[];
    baseline_mode: 'robust' | 'raw' | 'unavailable';
  };
  failure_groups: AnalyticsFailureGroup[];
  substitution_pairs: AnalyticsSubstitutionPair[];
}

const USAGE_SERVICE_TIMEOUT_MS = 30 * 1000;
const WRAPPED_SERVICE_TIMEOUT_MS = 60 * 1000;
const USAGE_SERVICE_TRANSFER_TIMEOUT_MS = 60 * 1000;
const USAGE_IMPORT_CHUNK_TIMEOUT_MS = 5 * 60 * 1000;
const CODEX_INSPECTION_RUN_TIMEOUT_MS = 10 * 60 * 1000;
export {
  ANALYTICS_CUBE_COLUMNS,
  ANALYTICS_TELEMETRY_DIMENSIONS,
  ANALYTICS_TELEMETRY_FAILURE_LANES,
  ANALYTICS_TPS_MODES,
  type AnalyticsCubeColumn,
  type AnalyticsTelemetryDimension,
  type AnalyticsTelemetryFailureLane,
  type AnalyticsTpsMode,
  LEGACY_USAGE_SERVICE_ID,
  LEGACY_USAGE_SERVICE_IDS,
  LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEY,
  LEGACY_USAGE_SERVICE_LAST_CPA_BASE_KEYS,
  USAGE_SERVICE_ID,
  USAGE_SERVICE_LAST_CPA_BASE_KEY,
  isUsageServiceId,
  readLastUsageServiceCpaBase,
} from './usageServiceIdentity';

export const normalizeUsageServiceBase = (input: string): string => normalizeApiBase(input);

const buildUrl = (base: string, path: string): string => {
  const normalized = normalizeUsageServiceBase(base).replace(/\/+$/, '');
  return `${normalized}${path}`;
};

const authHeaders = (managementKey?: string) => {
  if (!managementKey) return undefined;
  if (!isValidHeaderCredentialValue(managementKey)) {
    const apiError = new Error('Invalid admin key') as UsageServiceApiError;
    apiError.name = 'UsageServiceApiError';
    apiError.status = 401;
    apiError.code = 'invalid_admin_key';
    throw apiError;
  }
  return { Authorization: `Bearer ${managementKey}` };
};

const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object';

const readOptionalApiKeyAliasString = (value: unknown): string | undefined => {
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed || undefined;
};

const normalizeApiKeyAlias = (raw: unknown): ApiKeyAlias | null => {
  if (!isRecord(raw) || Array.isArray(raw)) return null;
  const apiKeyHash = typeof raw.apiKeyHash === 'string' ? raw.apiKeyHash.trim() : '';
  if (!apiKeyHash) return null;
  const alias = typeof raw.alias === 'string' ? raw.alias.trim() : '';
  const item: ApiKeyAlias = {
    apiKeyHash,
    alias,
  };
  if (typeof raw.updatedAtMs === 'number' && Number.isFinite(raw.updatedAtMs)) {
    item.updatedAtMs = raw.updatedAtMs;
  }
  const apiKeyId = readOptionalApiKeyAliasString(raw.apiKeyId);
  if (apiKeyId !== undefined) item.apiKeyId = apiKeyId;
  const maskedPreview = readOptionalApiKeyAliasString(raw.maskedPreview);
  if (maskedPreview !== undefined) item.maskedPreview = maskedPreview;
  const origin = readOptionalApiKeyAliasString(raw.origin);
  if (origin !== undefined) item.origin = origin;
  const lifecycle = readOptionalApiKeyAliasString(raw.lifecycle);
  if (lifecycle !== undefined) item.lifecycle = lifecycle;
  return item;
};

const normalizeApiKeyAliasesResponse = (raw: unknown): ApiKeyAliasesResponse => {
  if (!isRecord(raw) || Array.isArray(raw) || !Array.isArray(raw.items)) {
    return { items: [] };
  }
  return {
    items: raw.items.map(normalizeApiKeyAlias).filter((item): item is ApiKeyAlias => item !== null),
  };
};

const parseJsonRecord = (value: unknown): Record<string, unknown> | null => {
  if (isRecord(value)) return value;
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) return null;
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return isRecord(parsed) ? parsed : null;
  } catch {
    return null;
  }
};

const readUsageServiceErrorCode = (value: unknown): string => {
  const record = parseJsonRecord(value);
  if (!record || typeof record.code !== 'string') return '';
  return USAGE_SERVICE_ERROR_CODES.has(record.code) ? record.code : '';
};

const fallbackUsageServiceCodeByStatus = (status?: number): string => {
  switch (status) {
    case 401:
      return 'invalid_admin_key';
    case 405:
      return 'method_not_allowed';
    case 412:
    case 428:
      return 'usage_service_not_configured';
    default:
      return '';
  }
};

const extractUsageServiceErrorCode = (error: unknown, depth: number): string => {
  if (depth > 2) return '';
  if (axios.isAxiosError(error)) {
    return (
      readUsageServiceErrorCode(error.response?.data) ||
      fallbackUsageServiceCodeByStatus(error.response?.status)
    );
  }

  const record = parseJsonRecord(error);
  if (!record) return '';
  const directCode = typeof record.code === 'string' ? record.code : '';
  if (USAGE_SERVICE_ERROR_CODES.has(directCode)) return directCode;

  const nestedPayloadCode =
    readUsageServiceErrorCode(record.data) || readUsageServiceErrorCode(record.details);
  if (nestedPayloadCode) return nestedPayloadCode;

  if (isRecord(record.response)) {
    const responseCode =
      readUsageServiceErrorCode(record.response.data) ||
      fallbackUsageServiceCodeByStatus(
        typeof record.response.status === 'number' ? record.response.status : undefined
      );
    if (responseCode) return responseCode;
  }

  const topLevelStatus = typeof record.status === 'number' ? record.status : undefined;
  if (record.name === 'UsageServiceApiError') {
    const statusCode = fallbackUsageServiceCodeByStatus(topLevelStatus);
    if (statusCode) return statusCode;
  } else if (topLevelStatus === 428) {
    return 'usage_service_not_configured';
  }

  if ('cause' in record && record.cause !== undefined) {
    return extractUsageServiceErrorCode(record.cause, depth + 1);
  }
  return '';
};

export const getUsageServiceErrorCode = (error: unknown): string =>
  extractUsageServiceErrorCode(error, 0);

const readUsageServiceErrorMessage = (value: unknown): string => {
  const record = parseJsonRecord(value);
  if (!record) return '';
  if (typeof record.error === 'string') return record.error;
  if (typeof record.message === 'string') return record.message;
  return '';
};

const toUsageServiceApiError = (error: unknown): UsageServiceApiError => {
  if (axios.isAxiosError(error)) {
    const data = error.response?.data;
    const extractedCode = getUsageServiceErrorCode(error);
    const message =
      readUsageServiceErrorMessage(data) ||
      (error.response?.status === 503 && extractedCode === 'database_maintenance_active'
        ? 'Database index optimization is in progress. Please try again shortly (AI inference is unaffected).'
        : error.message || 'Manager Server request failed');
    const apiError = new Error(message) as UsageServiceApiError;
    apiError.name = 'UsageServiceApiError';
    apiError.status = error.response?.status;
    apiError.code = extractedCode || error.code;
    apiError.details = data;
    apiError.data = data;
    if (isProxyRedirectFailure(error)) {
      apiError.proxyRedirect = true;
    }
    return apiError;
  }

  if (error instanceof Error) return error as UsageServiceApiError;
  const fallback = new Error(
    typeof error === 'string' ? error : 'Manager Server request failed'
  ) as UsageServiceApiError;
  fallback.name = 'UsageServiceApiError';
  return fallback;
};

const withUsageServiceError = async <T>(operation: () => Promise<T>): Promise<T> => {
  try {
    return await operation();
  } catch (error) {
    throw toUsageServiceApiError(error);
  }
};

const readHeader = (headers: unknown, name: string): string => {
  if (!headers || typeof headers !== 'object') return '';
  const getter = (headers as { get?: (key: string) => unknown }).get;
  if (typeof getter === 'function') {
    const value = getter.call(headers, name);
    return value === undefined || value === null ? '' : String(value);
  }
  const target = name.toLowerCase();
  const entries = Object.entries(headers as Record<string, unknown>);
  const match = entries.find(([key]) => key.toLowerCase() === target);
  return match?.[1] === undefined || match?.[1] === null ? '' : String(match[1]);
};

const parseContentDispositionFilename = (value: string): string => {
  const utf8Match = value.match(/filename\*=UTF-8''([^;]+)/i);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim());
    } catch {
      return utf8Match[1].trim();
    }
  }
  const quotedMatch = value.match(/filename="([^"]+)"/i);
  if (quotedMatch?.[1]) return quotedMatch[1].trim();
  const plainMatch = value.match(/filename=([^;]+)/i);
  return plainMatch?.[1]?.trim() || '';
};

const runUsageAxiosRequest = async <T>(
  operation: () => Promise<T>,
  options?: { clearCacheOnUnauthorized?: boolean }
): Promise<T> => {
  try {
    return await operation();
  } catch (error) {
    if (
      options?.clearCacheOnUnauthorized !== false &&
      axios.isAxiosError(error) &&
      error.response?.status === 401
    ) {
      clearSwrCache();
    }
    throw error;
  }
};

const usageAxios = {
  get: <T = unknown>(
    url: string,
    config?: AxiosRequestConfig,
    options?: { clearCacheOnUnauthorized?: boolean }
  ) =>
    runUsageAxiosRequest(
      () => axios.get<T>(url, withSameOriginEdgeAuthAxiosConfig(url, config)),
      options
    ),
  post: <T = unknown>(
    url: string,
    data?: unknown,
    config?: AxiosRequestConfig,
    options?: { clearCacheOnUnauthorized?: boolean }
  ) =>
    runUsageAxiosRequest(
      () => axios.post<T>(url, data, withSameOriginEdgeAuthAxiosConfig(url, config)),
      options
    ),
  put: <T = unknown>(url: string, data?: unknown, config?: AxiosRequestConfig) =>
    runUsageAxiosRequest(() =>
      axios.put<T>(url, data, withSameOriginEdgeAuthAxiosConfig(url, config))
    ),
  patch: <T = unknown>(url: string, data?: unknown, config?: AxiosRequestConfig) =>
    runUsageAxiosRequest(() =>
      axios.patch<T>(url, data, withSameOriginEdgeAuthAxiosConfig(url, config))
    ),
  delete: <T = unknown>(url: string, config?: AxiosRequestConfig) =>
    runUsageAxiosRequest(() =>
      axios.delete<T>(url, withSameOriginEdgeAuthAxiosConfig(url, config))
    ),
};

const createCredentialHistoryApiError = (message: string, status: number): UsageServiceApiError => {
  const apiError = new Error(message) as UsageServiceApiError;
  apiError.name = 'UsageServiceApiError';
  apiError.status = status;
  apiError.code = 'request_failed';
  return apiError;
};

const buildCredentialHistoryUrl = (base: string, path: string): string => {
  const normalized = normalizeUsageServiceBase(base).replace(/\/+$/, '');
  if (!normalized || normalized.includes('?') || normalized.includes('#')) {
    throw createCredentialHistoryApiError('Invalid manager service base URL', 400);
  }
  return `${normalized}${path}`;
};

const postCredentialHistoryAction = async (
  base: string,
  path: string,
  payload: Record<string, unknown>,
  managementKey?: string,
  signal?: AbortSignal
): Promise<CredentialHistoryActionResponse> => {
  const response = await usageAxios.post<unknown>(
    buildCredentialHistoryUrl(base, path),
    payload,
    {
      timeout: USAGE_SERVICE_TIMEOUT_MS,
      headers: authHeaders(managementKey),
      signal,
    },
    { clearCacheOnUnauthorized: false }
  );
  const normalized = normalizeCredentialHistoryActionResponse(response.data);
  if (!normalized) {
    throw createCredentialHistoryApiError(
      'Invalid credential history action response',
      response.status
    );
  }
  return normalized;
};

export const usageServiceApi = {
  getInfo: async (base: string, managementKey?: string): Promise<UsageServiceInfo> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageServiceInfo>(
        buildUrl(base, '/usage-service/info'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  setup: async (
    base: string,
    payload: UsageServiceSetupRequest,
    adminKey?: string
  ): Promise<void> => {
    await withUsageServiceError(async () => {
      await usageAxios.post(buildUrl(base, '/setup'), payload, {
        timeout: USAGE_SERVICE_TIMEOUT_MS,
        headers: authHeaders(adminKey),
      });
    });
  },

  getManagerConfig: async (
    base: string,
    managementKey?: string
  ): Promise<ManagerConfigResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ManagerConfigResponse>(
        buildUrl(base, '/usage-service/config'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  saveManagerConfig: async (
    base: string,
    config: ManagerConfig,
    managementKey?: string
  ): Promise<ManagerConfigResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.put<ManagerConfigResponse>(
        buildUrl(base, '/usage-service/config'),
        { config },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  /**
   * `PATCH /usage-service/config` accepts one narrow action per request:
   * the request-monitoring switch (`{ enabled }`), collector tuning
   * (`{ collector }`), archive retention (`{ retention }`), or codex
   * inspection (`{ codexInspection }`). Combining actions or passing nested
   * `collector.enabled` is rejected with 400.
   */
  setRequestMonitoring: async (
    base: string,
    enabled: boolean,
    managementKey?: string
  ): Promise<ManagerConfigResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.patch<ManagerConfigResponse>(
        buildUrl(base, '/usage-service/config'),
        { enabled },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  patchSettings: async (
    base: string,
    patch:
      | { collector: Partial<Omit<ManagerCollectorConfig, 'enabled'>> }
      | {
          retention: Partial<
            Omit<
              ManagerRetentionConfig,
              'envLocked' | 'enabledEnvLocked' | 'retentionDaysEnvLocked'
            >
          >;
        },
    managementKey?: string
  ): Promise<ManagerConfigResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.patch<ManagerConfigResponse>(
        buildUrl(base, '/usage-service/config'),
        patch,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  patchManagerCodexInspection: async (
    base: string,
    codexInspection: ManagerCodexInspectionConfig,
    managementKey?: string
  ): Promise<ManagerConfigResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.patch<ManagerConfigResponse>(
        buildUrl(base, '/usage-service/config'),
        { codexInspection },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getMaintenanceStatus: async (
    base: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<UsageMaintenanceStatus> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageMaintenanceStatus>(
        buildUrl(base, '/v0/management/usage/maintenance'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  listArchives: async (
    base: string,
    managementKey?: string,
    params: { limit?: number; status?: string; mode?: string; cursor?: string } = {},
    signal?: AbortSignal
  ): Promise<UsageArchiveList> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageArchiveList>(
        buildUrl(base, '/v0/management/usage/archives'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params,
          signal,
        }
      );
      return response.data;
    });
  },

  previewArchive: async (
    base: string,
    managementKey: string | undefined,
    cutoffTimestampMs: number,
    signal?: AbortSignal
  ): Promise<UsageArchivePreview> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchivePreview>(
        buildUrl(base, '/v0/management/usage/archives/preview'),
        { cutoff_timestamp_ms: cutoffTimestampMs },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  createArchive: async (
    base: string,
    managementKey: string | undefined,
    cutoffTimestampMs: number,
    signal?: AbortSignal
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchiveStatusSummary>(
        buildUrl(base, '/v0/management/usage/archives'),
        { cutoff_timestamp_ms: cutoffTimestampMs },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  getArchiveStatus: async (
    base: string,
    managementKey: string | undefined,
    id: string,
    signal?: AbortSignal
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageArchiveStatusSummary>(
        buildUrl(base, `/v0/management/usage/archives/${encodeURIComponent(id)}`),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  verifyArchive: async (
    base: string,
    managementKey: string | undefined,
    id: string,
    wait = true,
    signal?: AbortSignal
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchiveStatusSummary>(
        buildUrl(base, `/v0/management/usage/archives/${encodeURIComponent(id)}/verify`),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: { wait },
          signal,
        }
      );
      return response.data;
    });
  },

  deleteArchive: async (
    base: string,
    managementKey: string | undefined,
    id: string,
    wait = true,
    signal?: AbortSignal
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchiveStatusSummary>(
        buildUrl(base, `/v0/management/usage/archives/${encodeURIComponent(id)}/delete`),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: { wait },
          signal,
        }
      );
      return response.data;
    });
  },

  resumeArchive: async (
    base: string,
    managementKey: string | undefined,
    id: string,
    wait = true,
    signal?: AbortSignal,
    expectedStage?: 'archiving' | 'verifying' | 'deleting'
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchiveStatusSummary>(
        buildUrl(base, `/v0/management/usage/archives/${encodeURIComponent(id)}/resume`),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: { wait, ...(expectedStage ? { expected_stage: expectedStage } : {}) },
          signal,
        }
      );
      return response.data;
    });
  },

  cancelArchive: async (
    base: string,
    managementKey: string | undefined,
    id: string,
    signal?: AbortSignal
  ): Promise<UsageArchiveStatusSummary> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageArchiveStatusSummary>(
        buildUrl(base, `/v0/management/usage/archives/${encodeURIComponent(id)}/cancel`),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  listCodexInspectionRuns: async (
    base: string,
    managementKey?: string,
    limit = 20
  ): Promise<CodexInspectionRunsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<CodexInspectionRunsResponse>(
        buildUrl(base, '/v0/management/codex-inspection/runs'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: { limit },
        }
      );
      return response.data;
    });
  },

  getCodexInspectionRun: async (
    base: string,
    managementKey: string | undefined,
    id: number
  ): Promise<CodexInspectionRunDetail> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<CodexInspectionRunDetail>(
        buildUrl(base, `/v0/management/codex-inspection/runs/${id}`),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  runCodexInspection: async (
    base: string,
    managementKey?: string
  ): Promise<CodexInspectionRunDetail> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<CodexInspectionRunDetail>(
        buildUrl(base, '/v0/management/codex-inspection/run'),
        undefined,
        {
          timeout: CODEX_INSPECTION_RUN_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  cancelCodexInspectionRun: async (
    base: string,
    managementKey: string | undefined,
    runId: number
  ): Promise<CodexInspectionRunDetail> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<CodexInspectionRunDetail>(
        buildUrl(base, `/v0/management/codex-inspection/runs/${runId}/cancel`),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  executeCodexInspectionActions: async (
    base: string,
    managementKey: string | undefined,
    runId: number,
    resultIds: number[],
    actionOverrides: CodexInspectionActionOverride[] = []
  ): Promise<CodexInspectionActionsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<CodexInspectionActionsResponse>(
        buildUrl(base, `/v0/management/codex-inspection/runs/${runId}/actions`),
        { resultIds, actionOverrides },
        {
          timeout: CODEX_INSPECTION_RUN_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getStatus: async (
    base: string,
    managementKey?: string,
    scope?: UsageServiceStatusScope
  ): Promise<UsageServiceStatus> => {
    return withUsageServiceError(async () => {
      const statusPath =
        scope === 'database-maintenance' ? '/status?scope=database-maintenance' : '/status';
      const response = await usageAxios.get<UsageServiceStatus>(buildUrl(base, statusPath), {
        timeout: USAGE_SERVICE_TIMEOUT_MS,
        headers: authHeaders(managementKey),
      });
      return response.data;
    });
  },

  runDatabaseMaintenance: async (
    base: string,
    managementKey?: string,
    options?: UsageServiceDatabaseMaintenanceRunOptions
  ): Promise<UsageServiceDatabaseMaintenanceActionResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageServiceDatabaseMaintenanceActionResponse>(
        buildUrl(base, '/usage-service/database-maintenance/run'),
        { acknowledgeSubscribeGap: Boolean(options?.acknowledgeSubscribeGap) },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  cancelDatabaseMaintenance: async (
    base: string,
    managementKey: string | undefined,
    operationId: string
  ): Promise<UsageServiceDatabaseMaintenanceActionResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageServiceDatabaseMaintenanceActionResponse>(
        buildUrl(base, '/usage-service/database-maintenance/cancel'),
        { operationId },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getAccountProcessingPolicy: async (
    base: string,
    managementKey?: string
  ): Promise<AccountProcessingPolicy> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<AccountProcessingPolicy>(
        buildUrl(base, '/usage-service/account-processing-policy'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getActiveQuotaCooldowns: async (
    base: string,
    managementKey?: string
  ): Promise<QuotaCooldownInfo[]> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<QuotaCooldownsResponse>(
        buildUrl(base, '/usage-service/quota-cooldowns'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data.items ?? [];
    });
  },

  recoverQuotaCooldown: async (
    base: string,
    managementKey: string,
    request: QuotaCooldownRecoveryRequest
  ): Promise<QuotaCooldownRecoveryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<QuotaCooldownRecoveryResponse>(
        buildUrl(base, '/usage-service/quota-cooldowns/recover'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  updateAccountProcessingPolicy: async (
    base: string,
    managementKey: string,
    patch: AccountProcessingPolicyPatch
  ): Promise<AccountProcessingPolicy> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.patch<AccountProcessingPolicy>(
        buildUrl(base, '/usage-service/account-processing-policy'),
        patch,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getUsage: async (base: string, managementKey?: string): Promise<UsagePayload> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsagePayload>(buildUrl(base, '/v0/management/usage'), {
        timeout: USAGE_SERVICE_TIMEOUT_MS,
        headers: authHeaders(managementKey),
      });
      return response.data;
    });
  },

  lookupModelPriceCandidates: async (
    base: string,
    model: string,
    query: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<ModelPriceSyncCandidateSet> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ModelPriceSyncCandidateSet>(
        buildUrl(base, '/v0/management/model-prices/candidates'),
        { params: { model, q: query }, headers: authHeaders(managementKey), signal }
      );
      return response.data;
    });
  },

  getModelPrices: async (base: string, managementKey?: string): Promise<ModelPricesResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ModelPricesResponse>(
        buildUrl(base, '/v0/management/model-prices'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getModelPriceUsageSummary: async (
    base: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<ModelPriceUsageSummaryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ModelPriceUsageSummaryResponse>(
        buildUrl(base, '/v0/management/model-prices/usage-summary'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  getModelPriceRuntimeModels: async (
    base: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<ModelPriceRuntimeModelsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ModelPriceRuntimeModelsResponse>(
        buildUrl(base, '/v0/management/model-prices/runtime-models'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  saveModelPrices: async (
    base: string,
    prices: Record<string, ModelPrice>,
    managementKey?: string,
    expectedRevision?: string
  ): Promise<ModelPricesResponse> => {
    return withUsageServiceError(async () => {
      const payload = expectedRevision ? { prices, expectedRevision } : { prices };
      const response = await usageAxios.put<ModelPricesResponse>(
        buildUrl(base, '/v0/management/model-prices'),
        payload,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  updateModelPriceAssociation: async (
    base: string,
    model: string,
    price: ModelPrice,
    expected: ModelPrice,
    managementKey?: string
  ): Promise<ModelPricesResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.put<ModelPricesResponse>(
        buildUrl(base, '/v0/management/model-prices/association'),
        { model, price, expected },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getApiKeyAliases: async (
    base: string,
    managementKey?: string
  ): Promise<ApiKeyAliasesResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<ApiKeyAliasesResponse>(
        buildUrl(base, '/v0/management/api-key-aliases'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return normalizeApiKeyAliasesResponse(response.data);
    });
  },

  saveApiKeyAliases: async (
    base: string,
    items: ApiKeyAlias[],
    managementKey?: string,
    activeApiKeyHashes?: string[],
    allowOrphanAliasCleanup?: boolean
  ): Promise<ApiKeyAliasesResponse> => {
    return withUsageServiceError(async () => {
      const body: {
        items: ApiKeyAlias[];
        activeApiKeyHashes?: string[];
        allowOrphanAliasCleanup?: boolean;
      } = { items };
      if (activeApiKeyHashes && activeApiKeyHashes.length > 0) {
        body.activeApiKeyHashes = activeApiKeyHashes;
      }
      if (allowOrphanAliasCleanup) {
        body.allowOrphanAliasCleanup = true;
      }
      const response = await usageAxios.put<ApiKeyAliasesResponse>(
        buildUrl(base, '/v0/management/api-key-aliases'),
        body,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return normalizeApiKeyAliasesResponse(response.data);
    });
  },

  deleteApiKeyAlias: async (
    base: string,
    apiKeyHash: string,
    managementKey?: string
  ): Promise<void> => {
    await withUsageServiceError(async () => {
      await usageAxios.delete(
        buildUrl(base, `/v0/management/api-key-aliases/${encodeURIComponent(apiKeyHash)}`),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
    });
  },

  listAccountActionCandidates: async (
    base: string,
    managementKey?: string,
    status = 'pending',
    limit = 100
  ): Promise<AccountActionCandidatesResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<AccountActionCandidatesResponse>(
        buildUrl(base, '/v0/management/account-action-candidates'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: { status, limit },
        }
      );
      return response.data;
    });
  },

  ignoreAccountActionCandidate: async (
    base: string,
    managementKey: string | undefined,
    id: number
  ): Promise<AccountActionCandidateResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AccountActionCandidateResponse>(
        buildUrl(
          base,
          `/v0/management/account-action-candidates/${encodeURIComponent(String(id))}/ignore`
        ),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  resolveAccountActionCandidate: async (
    base: string,
    managementKey: string | undefined,
    id: number
  ): Promise<AccountActionCandidateResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AccountActionCandidateResponse>(
        buildUrl(
          base,
          `/v0/management/account-action-candidates/${encodeURIComponent(String(id))}/resolve`
        ),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  enableAccountActionCandidate: async (
    base: string,
    managementKey: string | undefined,
    id: number
  ): Promise<AccountActionCandidateResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AccountActionCandidateResponse>(
        buildUrl(
          base,
          `/v0/management/account-action-candidates/${encodeURIComponent(String(id))}/enable`
        ),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  deleteAccountActionCandidateAuthFile: async (
    base: string,
    managementKey: string | undefined,
    id: number
  ): Promise<AccountActionCandidateResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.delete<AccountActionCandidateResponse>(
        buildUrl(
          base,
          `/v0/management/account-action-candidates/${encodeURIComponent(String(id))}/auth-file`
        ),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  syncModelPrices: async (
    base: string,
    managementKey?: string,
    modelsOrRequest?: string[] | ModelPriceSyncRequest,
    options?: ModelPriceSyncOptions
  ): Promise<ModelPriceSyncResponse> => {
    return withUsageServiceError(async () => {
      let payload: ModelPriceSyncRequest = {};
      if (Array.isArray(modelsOrRequest)) {
        payload = {
          models: modelsOrRequest,
          ...(options?.includeRuntimeModels ? { includeRuntimeModels: true } : {}),
        };
      } else if (modelsOrRequest && typeof modelsOrRequest === 'object') {
        payload = {
          ...(modelsOrRequest.models !== undefined ? { models: modelsOrRequest.models } : {}),
          ...(modelsOrRequest.includeRuntimeModels || options?.includeRuntimeModels
            ? { includeRuntimeModels: true }
            : {}),
        };
      } else if (options?.includeRuntimeModels) {
        payload = { includeRuntimeModels: true };
      }

      const response = await usageAxios.post<ModelPriceSyncResponse>(
        buildUrl(base, '/v0/management/model-prices/sync'),
        payload,
        {
          timeout: 45 * 1000,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  exportUsage: async (base: string, managementKey?: string): Promise<UsageExportResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<Blob>(buildUrl(base, '/v0/management/usage/export'), {
        timeout: USAGE_SERVICE_TRANSFER_TIMEOUT_MS,
        headers: authHeaders(managementKey),
        responseType: 'blob',
      });
      const contentDisposition = readHeader(response.headers, 'content-disposition');
      return {
        blob: response.data,
        filename: parseContentDispositionFilename(contentDisposition) || 'usage-events.jsonl',
      };
    });
  },

  importUsage: async (
    base: string,
    payload: Blob | string,
    managementKey?: string
  ): Promise<UsageImportResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageImportResponse>(
        buildUrl(base, '/v0/management/usage/import'),
        payload,
        {
          timeout: USAGE_SERVICE_TRANSFER_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  createUsageImportSession: async (
    base: string,
    filename: string,
    sizeBytes: number,
    managementKey?: string,
    resumeKey?: string,
    signal?: AbortSignal
  ): Promise<UsageImportSession> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageImportSession>(
        buildUrl(base, '/v0/management/usage/import-sessions'),
        {
          filename,
          size_bytes: sizeBytes,
          ...(resumeKey ? { resume_key: resumeKey } : {}),
        },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  getUsageImportSession: async (
    base: string,
    sessionId: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<UsageImportSession> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageImportSession>(
        buildUrl(base, `/v0/management/usage/import-sessions/${encodeURIComponent(sessionId)}`),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  listUsageImportSessions: async (
    base: string,
    managementKey?: string,
    options: UsageImportSessionListOptions = {},
    signal?: AbortSignal
  ): Promise<UsageImportSessionList> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageImportSessionList>(
        buildUrl(base, '/v0/management/usage/import-sessions'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: {
            ...(options.status ? { status: options.status } : {}),
            limit: options.limit ?? 20,
            ...(options.cursor ? { cursor: options.cursor } : {}),
          },
          signal,
        }
      );
      return response.data;
    });
  },

  uploadUsageImportSessionChunk: async (
    base: string,
    sessionId: string,
    offset: number,
    chunk: Blob,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<UsageImportSession> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.put<UsageImportSession>(
        buildUrl(
          base,
          `/v0/management/usage/import-sessions/${encodeURIComponent(sessionId)}/chunk?offset=${offset}`
        ),
        chunk,
        {
          timeout: USAGE_IMPORT_CHUNK_TIMEOUT_MS,
          headers: {
            ...(authHeaders(managementKey) ?? {}),
            'Content-Type': 'application/octet-stream',
          },
          signal,
        }
      );
      return response.data;
    });
  },

  completeUsageImportSession: async (
    base: string,
    sessionId: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<UsageImportSession> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<UsageImportSession>(
        buildUrl(
          base,
          `/v0/management/usage/import-sessions/${encodeURIComponent(sessionId)}/complete`
        ),
        undefined,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },

  cancelUsageImportSession: async (
    base: string,
    sessionId: string,
    managementKey?: string
  ): Promise<UsageImportSession> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.delete<UsageImportSession>(
        buildUrl(base, `/v0/management/usage/import-sessions/${encodeURIComponent(sessionId)}`),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
        }
      );
      return response.data;
    });
  },

  getCredentialHistory: async (
    base: string,
    managementKey?: string,
    signal?: AbortSignal,
    options?: { displayMode?: 'masked' | 'full' }
  ): Promise<CredentialHistoryStatus> => {
    return withUsageServiceError(async () => {
      const endpoint =
        options?.displayMode === 'full'
          ? '/usage-service/credential-history?display=full'
          : '/usage-service/credential-history';
      const response = await usageAxios.get<unknown>(
        buildCredentialHistoryUrl(base, endpoint),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        },
        { clearCacheOnUnauthorized: false }
      );
      const normalized = normalizeCredentialHistoryStatus(response.data);
      if (!normalized) {
        throw createCredentialHistoryApiError(
          'Invalid credential history response',
          response.status
        );
      }
      return normalized;
    });
  },

  confirmCredentialHistory: async (
    base: string,
    request: CredentialHistoryActionRequest,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<CredentialHistoryActionResponse> => {
    return withUsageServiceError(async () => {
      if (!isValidCredentialHistoryActionRequest(request)) {
        throw createCredentialHistoryApiError('Invalid credential history action request', 400);
      }
      return postCredentialHistoryAction(
        base,
        '/usage-service/credential-history/confirm',
        { id: request.id.trim(), revision: request.revision },
        managementKey,
        signal
      );
    });
  },

  revokeCredentialHistory: async (
    base: string,
    request: CredentialHistoryActionRequest,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<CredentialHistoryActionResponse> => {
    return withUsageServiceError(async () => {
      if (!isValidCredentialHistoryActionRequest(request)) {
        throw createCredentialHistoryApiError('Invalid credential history action request', 400);
      }
      return postCredentialHistoryAction(
        base,
        '/usage-service/credential-history/revoke',
        { id: request.id.trim(), revision: request.revision },
        managementKey,
        signal
      );
    });
  },

  rescanCredentialHistory: async (
    base: string,
    managementKey?: string,
    signal?: AbortSignal
  ): Promise<CredentialHistoryActionResponse> => {
    return withUsageServiceError(async () =>
      postCredentialHistoryAction(
        base,
        '/usage-service/credential-history/rescan',
        {},
        managementKey,
        signal
      )
    );
  },
};

export const dashboardApi = {
  getSummary: async (
    base: string,
    managementKey: string | undefined,
    params: DashboardSummaryParams
  ): Promise<DashboardSummaryResponse> => {
    return withUsageServiceError(async () => {
      const query: Record<string, number> = {
        today_start_ms: params.todayStartMs,
      };
      if (params.nowMs !== undefined) query.now_ms = params.nowMs;
      if (params.topModels !== undefined) query.top_models = params.topModels;
      if (params.recentFailures !== undefined) query.recent_failures = params.recentFailures;

      const response = await usageAxios.get<DashboardSummaryResponse>(
        buildUrl(base, '/v0/management/dashboard/summary'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params: query,
        }
      );
      return response.data;
    });
  },
};

export const monitoringAnalyticsApi = {
  getHeaderSnapshots: async (
    base: string,
    managementKey: string | undefined,
    params: { days?: number; limit?: number } = {},
    signal?: AbortSignal
  ): Promise<UsageHeaderSnapshotsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.get<UsageHeaderSnapshotsResponse>(
        buildUrl(base, '/v0/management/monitoring/header-snapshots'),
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          params,
          signal,
        }
      );
      return response.data;
    });
  },
  getAccountHistory: async (
    base: string,
    managementKey: string | undefined,
    request: MonitoringAccountHistoryRequest,
    signal?: AbortSignal
  ): Promise<MonitoringAccountHistoryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<MonitoringAccountHistoryResponse>(
        buildUrl(base, '/v0/management/monitoring/account-history'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAccountWindowUsage: async (
    base: string,
    managementKey: string | undefined,
    request: MonitoringAccountWindowUsageRequest,
    signal?: AbortSignal
  ): Promise<MonitoringAccountWindowUsageResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<MonitoringAccountWindowUsageResponse>(
        buildUrl(base, '/v0/management/monitoring/account-window-usage'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalytics: async (
    base: string,
    managementKey: string | undefined,
    request: MonitoringAnalyticsRequest,
    signal?: AbortSignal
  ): Promise<MonitoringAnalyticsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<MonitoringAnalyticsResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalyticsCube: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsCubeRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsCubeResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsCubeResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/cube'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalyticsClients: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsClientsRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsClientsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsClientsResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/clients'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalyticsTelemetry: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsTelemetryRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsTelemetryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsTelemetryResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/telemetry'),
        request,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      const data = response.data;
      return {
        ...data,
        buckets: Array.isArray(data.buckets)
          ? data.buckets.map((bucket) => ({
              ...bucket,
              client_canceled_499:
                typeof bucket.client_canceled_499 === 'number' &&
                Number.isFinite(bucket.client_canceled_499)
                  ? bucket.client_canceled_499
                  : 0,
            }))
          : [],
        substitution_pairs: Array.isArray(data.substitution_pairs)
          ? data.substitution_pairs.map((pair) => ({
              ...pair,
              is_variant_suffix: Boolean(pair.is_variant_suffix),
            }))
          : [],
      };
    });
  },
  getAnalyticsWrappedSummary: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsWrappedRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsWrappedSummaryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsWrappedSummaryResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/wrapped/summary'),
        request,
        {
          timeout: WRAPPED_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalyticsWrappedHighlights: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsWrappedRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsWrappedHighlightsResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsWrappedHighlightsResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/wrapped/highlights'),
        request,
        {
          timeout: WRAPPED_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  getAnalyticsWrappedStory: async (
    base: string,
    managementKey: string | undefined,
    request: AnalyticsWrappedRequest,
    signal?: AbortSignal
  ): Promise<AnalyticsWrappedStoryResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AnalyticsWrappedStoryResponse>(
        buildUrl(base, '/v0/management/monitoring/analytics/wrapped/story'),
        request,
        {
          timeout: WRAPPED_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
};

export type AnalyticsWrappedMode = 'calendar_year' | 'trailing_365d' | 'custom';
export type AnalyticsWrappedScopeKind = 'instance' | 'api_key';

export interface AnalyticsWrappedRequest {
  mode?: AnalyticsWrappedMode;
  year?: number;
  from_ms?: number;
  to_ms?: number;
  timezone?: string;
  scope?: {
    kind?: AnalyticsWrappedScopeKind;
    api_key_hash?: string;
  };
}

export interface AnalyticsWrappedSnapshotMeta {
  generated_at_ms: number;
  cube_watermark_event_id?: number;
  cube_structure_revision?: string;
  pricing_revision?: string;
  mode: AnalyticsWrappedMode;
  year?: number;
  from_ms: number;
  to_ms: number;
  from_date: string;
  to_date: string;
  timezone: string;
  timezone_subhour_approximated: boolean;
  scope_kind: AnalyticsWrappedScopeKind;
  scope_label: string;
}

export interface AnalyticsWrappedSummaryCoverage {
  source: string;
  cube_ready: boolean;
  pre_cube_deleted_history: boolean;
  historical_banding_partial: boolean;
  raw_deleted_event_count: number;
  incomplete: boolean;
  incomplete_days?: Array<{ day: string; reason?: string }>;
  first_stored_ms?: number | null;
  is_partial_year: boolean;
  window_days: number;
  active_span_days: number;
  limitations?: string[];
}

export interface AnalyticsWrappedPricingTruth {
  basis: string;
  pricing_unavailable: boolean;
  priced_requests: number;
  total_requests: number;
  priced_ratio: number;
  unpriced_requests: number;
  historical_banding_partial: boolean;
  degraded_reason?: string;
}

export interface AnalyticsWrappedTotals {
  requests: number;
  success_requests: number;
  failed_requests: number;
  success_rate_pct: number;
  total_tokens: number;
  uncached_input_tokens: number;
  cache_read_tokens: number;
  cache_creation_tokens: number;
  regular_output_tokens: number;
  reasoning_tokens: number;
  long_context_input_tokens: number;
  long_context_ratio: number;
  active_days: number;
  longest_streak_days: number;
  longest_streak_from?: string;
  longest_streak_to?: string;
  peak_day_date?: string;
  peak_day_tokens: number;
  peak_hour: number;
  night_share_pct: number;
  weekend_share_pct: number;
  estimated_cost_usd: number | null;
  estimated_cache_net_saving_usd: number | null;
  cache_hit_ratio: number;
  avg_latency_ms: number | null;
  avg_ttft_ms: number | null;
  avg_stream_tps: number | null;
}

export interface AnalyticsWrappedDailyPoint {
  day_idx: number;
  date: string;
  tokens: number;
  calls: number;
  dominant_model_idx: number;
  by_model?: number[];
}

export interface AnalyticsWrappedMonthSummary {
  month: string;
  tokens: number;
  calls: number;
  estimated_cost_usd: number | null;
  unpriced_requests: number;
}

export interface AnalyticsWrappedModelSummary {
  name: string;
  tokens: number;
  calls: number;
  share_pct: number;
  estimated_cost_usd: number | null;
  unpriced_requests: number;
  first_day?: string;
  last_day?: string;
  long_context_tokens: number;
}

export interface AnalyticsWrappedModelReign {
  model_idx: number;
  model_name: string;
  start_day: number;
  end_day: number;
  start_date: string;
  end_date: string;
  share_pct: number;
}

export interface AnalyticsWrappedProviderSummary {
  name: string;
  tokens: number;
  calls: number;
  share_pct: number;
  success_rate_pct: number;
  avg_ttft_ms: number | null;
  avg_stream_tps: number | null;
}

export interface AnalyticsWrappedGatewayShield {
  distinct_providers: number;
  distinct_credentials: number;
  distinct_api_keys: number;
  success_rate_pct: number;
  avg_ttft_ms: number | null;
  avg_stream_tps: number | null;
}

export interface AnalyticsWrappedSummaryResponse {
  snapshot: AnalyticsWrappedSnapshotMeta;
  coverage: AnalyticsWrappedSummaryCoverage;
  pricing_truth: AnalyticsWrappedPricingTruth;
  totals: AnalyticsWrappedTotals;
  hourly_activity: Array<[number, number, number, number, number]>;
  daily_series: AnalyticsWrappedDailyPoint[];
  hourly_distribution: number[];
  hourly_tokens: number[];
  months: AnalyticsWrappedMonthSummary[];
  models: AnalyticsWrappedModelSummary[];
  reigns: AnalyticsWrappedModelReign[];
  providers: AnalyticsWrappedProviderSummary[];
  gateway_shield: AnalyticsWrappedGatewayShield;
  available_years: number[];
}

export interface AnalyticsWrappedHighlightsCoverage {
  mode: string;
  fact_requests: number | null;
  retained_requests: number;
  retention_start_ms: number | null;
  is_truncated_by_retention: boolean;
  truncated_by_work_limit: boolean;
  incomplete: boolean;
  incomplete_days?: Array<{ day: string; reason?: string }>;
  limitations?: string[];
}

export interface AnalyticsWrappedHighlightsResponse {
  snapshot: AnalyticsWrappedSnapshotMeta;
  coverage: AnalyticsWrappedHighlightsCoverage;
  clients: AnalyticsClientCategoryRow[];
  concurrency: {
    peak: number;
    peak_at_ms: number;
    basis: string;
    sampled_requests: number;
  } | null;
  peak_minute_burst?: {
    window_start_ms: number;
    window_end_ms: number;
    peak_at_ms: number;
    peak_count: number;
    total_in_window: number;
    window_started_count?: number;
    window_overlapping_count?: number;
    sampled?: boolean;
    truncated_by_work_limit?: boolean;
    traces: Array<{
      offset_ms: number;
      duration_ms: number;
      ttft_ms: number;
      model: string;
      output_tokens: number;
      failed: boolean;
      continues_before?: boolean;
      continues_after?: boolean;
      active_at_peak?: boolean;
    }>;
  } | null;
  peak_day_clues?: {
    date: string;
    top_client?: string;
    top_models?: string[];
    peak_window_start: number;
    peak_window_end: number;
    calls: number;
  } | null;
  longest_request: {
    latency_ms: number;
    ttft_ms: number;
    model: string;
    output_tokens: number;
    reasoning_tokens: number;
    at_ms: number;
  } | null;
  first_request?: {
    at_ms: number;
    model: string;
    input_tokens: number;
    output_tokens: number;
    total_tokens: number;
  } | null;
  latest_night_request?: {
    at_ms: number;
    model: string;
    input_tokens: number;
    output_tokens: number;
    total_tokens: number;
  } | null;
  biggest_request?: {
    at_ms: number;
    model: string;
    input_tokens: number;
    output_tokens: number;
    total_tokens: number;
  } | null;
  effort: {
    observed_requests: number;
    total_success_requests: number;
    top_effort_requests: number;
    top_effort_share_pct: number;
    top_effort_tokens: number;
    top_effort_token_share_pct: number;
  } | null;
  substitutions: {
    total_substituted_calls: number;
    top_pairs: Array<{
      requested_model: string;
      actual_model: string;
      calls: number;
    }>;
  };
}

export interface AnalyticsWrappedStoryResponse {
  snapshot_id: string;
  generated_at_ms: number;
  summary: AnalyticsWrappedSummaryResponse;
  highlights: AnalyticsWrappedHighlightsResponse;
}
export const accountQuotaSnapshotApi = {
  write: async (
    base: string,
    managementKey: string | undefined,
    entries: AccountQuotaSnapshotWriteEntry[],
    signal?: AbortSignal
  ): Promise<AccountQuotaSnapshotWriteResponse> => {
    return withUsageServiceError(async () => {
      const response = await usageAxios.post<AccountQuotaSnapshotWriteResponse>(
        buildUrl(base, '/v0/management/quota-snapshots'),
        { entries },
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
  query: async (
    base: string,
    managementKey: string | undefined,
    accounts: AccountQuotaSnapshotQueryAccount[],
    options: {
      nowMs?: number;
      includeInactive?: boolean;
      includePreviousPeriodEvidence?: boolean;
      /** Current limits only, without the accounting cycle and forecast. */
      latestOnly?: boolean;
    } = {},
    signal?: AbortSignal
  ): Promise<AccountQuotaSnapshotQueryResponse> => {
    return withUsageServiceError(async () => {
      const payload: {
        accounts: AccountQuotaSnapshotQueryAccount[];
        now_ms?: number;
        include_inactive?: boolean;
        include_previous_period_evidence?: boolean;
        latest_only?: boolean;
      } = {
        accounts,
        now_ms: options.nowMs,
        include_inactive: options.includeInactive,
      };
      if (options.includePreviousPeriodEvidence !== undefined) {
        payload.include_previous_period_evidence = options.includePreviousPeriodEvidence;
      }
      if (options.latestOnly) payload.latest_only = true;
      const response = await usageAxios.post<AccountQuotaSnapshotQueryResponse>(
        buildUrl(base, '/v0/management/quota-snapshots/query'),
        payload,
        {
          timeout: USAGE_SERVICE_TIMEOUT_MS,
          headers: authHeaders(managementKey),
          signal,
        }
      );
      return response.data;
    });
  },
};
