package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	adaptersqliteidentityprojection "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityprojection"
	adaptersqliteidentity "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identitystore"
	credentiallineagedomain "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	identityprojectionports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
	identitystoreports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/accountaction"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/apikeyalias"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/codexinspection"
	credentiallineagerepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/credentiallineage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/datamigration"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/deadletter"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/modelprice"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotacooldown"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotasnapshot"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/setting"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageaggregate"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagearchive"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagecube"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageevent"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagemonitoring"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usageprojection"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagerollup"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

type Setup = model.Setup
type ManagerConfig = model.ManagerConfig
type AdminCredential = model.AdminCredential
type BootstrapState = model.BootstrapState
type ManagerCPAConnectionConfig = model.ManagerCPAConnectionConfig
type ManagerCollectorConfig = model.ManagerCollectorConfig
type ManagerCodexInspectionConfig = model.ManagerCodexInspectionConfig
type ManagerCodexInspectionScheduleConfig = model.ManagerCodexInspectionScheduleConfig
type ManagerExternalUsageServiceConfig = model.ManagerExternalUsageServiceConfig
type ManagerRetentionConfig = model.ManagerRetentionConfig
type ManagerCollectorPatch = model.ManagerCollectorPatch
type ManagerRetentionPatch = model.ManagerRetentionPatch
type ManagerCodexInspectionPatch = model.ManagerCodexInspectionPatch
type ManagerCodexInspectionSchedulePatch = model.ManagerCodexInspectionSchedulePatch
type EmbeddedRuntimeDesiredLifecycle = model.EmbeddedRuntimeDesiredLifecycle
type EmbeddedRuntimeDesiredState = model.EmbeddedRuntimeDesiredState
type CodexInspectionRun = model.CodexInspectionRun
type CodexInspectionResult = model.CodexInspectionResult
type CodexInspectionLog = model.CodexInspectionLog
type CodexInspectionDisableOwnership = model.CodexInspectionDisableOwnership
type CodexInspectionLease = model.CodexInspectionLease
type InsertResult = model.InsertResult
type LegacyQuotaSnapshotBackfillResult = quotasnapshot.LegacyBackfillResult
type ModelPrice = model.ModelPrice
type ModelPriceContextTier = model.ModelPriceContextTier
type ModelPriceServiceTier = model.ModelPriceServiceTier
type ModelPriceSyncResult = model.ModelPriceSyncResult
type ModelUsageStat = model.ModelUsageStat
type ModelUsageSummary = model.ModelUsageSummary
type APIKeyAlias = model.APIKeyAlias
type QuotaCooldown = model.QuotaCooldown
type QuotaCooldownUpsert = model.QuotaCooldownUpsert
type AccountQuotaSnapshot = model.AccountQuotaSnapshot
type AccountActionCandidate = model.AccountActionCandidate
type AccountActionCandidateUpsert = model.AccountActionCandidateUpsert
type AutomationSettings = model.AutomationSettings
type DataMigrationState = datamigration.State
type DataMigrationBatchResult = datamigration.BatchResult

var DefaultCodexInspectionConfig = model.DefaultCodexInspectionConfig
var NormalizeCodexInspectionConfig = model.NormalizeCodexInspectionConfig
var (
	ErrUsageHourlyIdentityRepairInvalidRequest    = usageaggregate.ErrHourlyIdentityRepairInvalidRequest
	ErrUsageHourlyIdentityRepairSourceIncomplete  = usageaggregate.ErrHourlyIdentityRepairSourceIncomplete
	ErrUsageHourlyIdentityRepairNotReady          = usageaggregate.ErrHourlyIdentityRepairNotReady
	ErrUsageHourlyIdentityRepairMaintenanceLocked = usageaggregate.ErrHourlyIdentityRepairMaintenanceLocked
)

// Aggregation result types re-exported for service-layer consumers.
type Aggregate = usageevent.Aggregate
type ModelStat = usageevent.ModelStat
type RecentFailure = usageevent.RecentFailure
type AnalyticsFilter = usageevent.AnalyticsFilter
type TimelinePoint = usageevent.TimelinePoint
type LatencyPercentiles = usageevent.LatencyPercentiles
type LatencySummary = usageevent.LatencySummary
type HourlyPoint = usageevent.HourlyPoint
type FilterOptionValues = usageevent.FilterOptionValues
type FilterSelectorValues = usageevent.FilterSelectorValues
type HeatmapPoint = usageevent.HeatmapPoint
type ChannelModelStat = usageevent.ChannelModelStat
type ChannelProviderModelStat = usageevent.ChannelProviderModelStat
type FailureSourceStat = usageevent.FailureSourceStat
type AccountModelStat = usageevent.AccountModelStat
type CredentialModelStat = usageevent.CredentialModelStat
type CredentialTimelinePoint = usageevent.CredentialTimelinePoint
type APIKeyTimelinePoint = usageevent.APIKeyTimelinePoint
type APIKeyModelStat = usageevent.APIKeyModelStat
type TaskBucket = usageevent.TaskBucket
type TaskBucketSummary = usageevent.TaskBucketSummary
type EventPageItem = usageevent.EventPageItem
type EventsPage = usageevent.EventsPage
type HeaderSnapshot = usageevent.HeaderSnapshot
type AccountWindowUsageQuery = usageevent.AccountWindowUsageQuery
type AccountWindowModelStat = usageevent.AccountWindowModelStat
type LatestAccountRequestQuery = usageevent.LatestAccountRequestQuery
type LatestAccountRequest = usageevent.LatestAccountRequest
type AccountRecentBucketRow = usageevent.AccountRecentBucketRow
type UsageRollupCheckpoint = usagerollup.Checkpoint
type UsageRollupCatchUpResult = usagerollup.CatchUpResult
type AccountHistoryRollupRow = usagerollup.AccountHistoryRow
type DashboardHourlyRollupRow = usagerollup.DashboardHourlyRow
type UsageHourlyAggregateState = usageaggregate.State
type UsageHourlyAggregateCatchUpResult = usageaggregate.CatchUpResult
type UsageHourlyAggregateFilter = usageaggregate.Filter
type UsageHourlyAggregateRow = usageaggregate.Row
type UsageHourlyIdentityRepairOptions = usageaggregate.HourlyIdentityRepairOptions
type UsageHourlyIdentityRepairBucketResult = usageaggregate.HourlyIdentityRepairBucketResult
type UsageHourlyIdentityRepairResult = usageaggregate.HourlyIdentityRepairResult
type UsagePricingState = usagepricing.State
type UsagePricingCatchUpResult = usagepricing.CatchUpResult
type UsagePricingHourlyFilter = usagepricing.HourlyFilter
type UsagePricingHourlyRow = usagepricing.HourlyRow
type UsagePricingAccountRow = usagepricing.AccountRow
type UsageAnalyticsCubeState = usagecube.State
type UsageAnalyticsCubeCatchUpResult = usagecube.CatchUpResult
type UsageAnalyticsCubeFilter = usagecube.Filter
type UsageAnalyticsCubeRow = usagecube.Row
type UsageAnalyticsCubeCoverage = usagecube.Coverage
type UsageAnalyticsCubeRangeResult = usagecube.RangeResult
type UsageClassificationBackfillResult = usageevent.ClassificationBackfillResult
type UsageMonitoringState = usagemonitoring.State
type UsageMonitoringCatchUpResult = usagemonitoring.CatchUpResult
type UsageArchivePreview = usagearchive.Preview
type UsageArchiveRun = usagearchive.Run
type UsageArchiveRunListFilter = usagearchive.RunListFilter
type UsageArchiveRunListResult = usagearchive.RunListResult
type UsageArchiveSegment = usagearchive.Segment
type UsageArchiveRecord = usagearchive.Record
type UsageArchiveRecordRef = usagearchive.RecordRef
type UsageArchiveDeleteBatchResult = usagearchive.DeleteBatchResult
type UsageArchiveRawCoverage = usagearchive.RawCoverage
type UsageArchiveCoverageIncompleteDay = usagearchive.CoverageIncompleteDay
type UsageMaintenanceLock = usagearchive.MaintenanceLock
type UsageMaintenanceCounts = usagearchive.MaintenanceCounts
type SQLitePageStats = sqliterepo.PageStats

type UsageHourlyPricingSnapshot struct {
	AggregateRows      []UsageHourlyAggregateRow
	AggregateState     UsageHourlyAggregateState
	AggregateAvailable bool
	PricingRows        []UsagePricingHourlyRow
	PricingState       UsagePricingState
	PricingAvailable   bool
	Prices             map[string]ModelPrice
	CoverageDiagnostic UsagePricingCoverageDiagnostic
}

type UsagePricingAccountSnapshot struct {
	CoreRows                     []AccountHistoryRollupRow
	Rows                         []UsagePricingAccountRow
	State                        UsagePricingState
	Available                    bool
	PricingIncompleteAccountKeys map[string]struct{}
	Prices                       map[string]ModelPrice
}

type Store struct {
	db                             *sql.DB
	modelPricesMu                  sync.RWMutex
	derivedMaintenanceMu           sync.Mutex
	derivedMaintenanceStopped      bool
	derivedMaintenanceWGs          []func()
	derivedMaintenanceInitialDelay time.Duration
	derivedMaintenanceWritePress   func() bool

	Settings            setting.Repository
	UsageEvents         usageevent.Repository
	DeadLetters         deadletter.Repository
	ModelPrices         modelprice.Repository
	APIKeyAliases       apikeyalias.Repository
	AccountActions      accountaction.Repository
	CodexInspections    codexinspection.Repository
	CredentialLineage   *credentiallineagerepo.Repository
	DataMigrations      datamigration.Repository
	QuotaCooldowns      quotacooldown.Repository
	QuotaSnapshots      quotasnapshot.Repository
	UsageAggregates     usageaggregate.Repository
	UsagePricing        usagepricing.Repository
	UsageCube           usagecube.Repository
	UsageMonitoring     usagemonitoring.Repository
	UsageRollups        usagerollup.Repository
	Identities          identitystoreports.Repository
	IdentityProjections identityprojectionports.Repository
	UsageArchives       *usagearchive.Repository
}

func (s *Store) FreshStore() freshstore.Store { return freshstore.New(s.db) }

// SQLDB shares the Store-owned pool with composition-root repository adapters.
// Callers must not close it; the Store retains the connection lifetime.
func (s *Store) SQLDB() *sql.DB { return s.db }

func Open(path string, protector ...*security.Protector) (*Store, error) {
	db, err := sqliterepo.Open(path)
	if err != nil {
		return nil, err
	}
	return New(db, protector...), nil
}

func New(db *sql.DB, protector ...*security.Protector) *Store {
	return &Store{
		db:                  db,
		Settings:            setting.New(db, protector...),
		UsageEvents:         usageevent.New(db),
		DeadLetters:         deadletter.New(db),
		ModelPrices:         modelprice.New(db),
		APIKeyAliases:       apikeyalias.New(db),
		AccountActions:      accountaction.New(db),
		CodexInspections:    codexinspection.New(db),
		CredentialLineage:   credentiallineagerepo.New(db),
		DataMigrations:      datamigration.New(db),
		QuotaCooldowns:      quotacooldown.New(db),
		QuotaSnapshots:      quotasnapshot.New(db),
		UsageAggregates:     usageaggregate.New(db),
		UsagePricing:        usagepricing.New(db),
		UsageCube:           usagecube.New(db),
		UsageMonitoring:     usagemonitoring.New(db),
		UsageRollups:        usagerollup.New(db),
		Identities:          adaptersqliteidentity.New(db),
		IdentityProjections: adaptersqliteidentityprojection.New(db),
		UsageArchives:       usagearchive.New(db),
	}
}

// LoadActiveCredentialLineageGraph reads the store's active lineage snapshot.
func (s *Store) LoadActiveCredentialLineageGraph(ctx context.Context, providers ...string) (*credentiallineagedomain.ActiveLineageGraph, error) {
	return s.CredentialLineage.LoadActiveLineageGraph(ctx, providers...)
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) SetDerivedMaintenanceInitialDelay(d time.Duration) {
	if s == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.derivedMaintenanceMu.Lock()
	s.derivedMaintenanceInitialDelay = d
	s.derivedMaintenanceMu.Unlock()
}

func (s *Store) SetDerivedMaintenanceWritePressureFunc(fn func() bool) {
	if s == nil {
		return
	}
	s.derivedMaintenanceMu.Lock()
	s.derivedMaintenanceWritePress = fn
	s.derivedMaintenanceMu.Unlock()
}

func (s *Store) StartDerivedMaintenance(ctx context.Context) {
	if s == nil || s.db == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	s.derivedMaintenanceMu.Lock()
	if s.derivedMaintenanceStopped || ctx.Err() != nil {
		s.derivedMaintenanceMu.Unlock()
		return
	}
	wait := sqliterepo.StartDerivedMaintenanceTrackedWithOptions(ctx, s.db, sqliterepo.DerivedMaintenanceOptions{
		InitialDelay:  s.derivedMaintenanceInitialDelay,
		WritePressure: s.derivedMaintenanceWritePress,
	})
	s.derivedMaintenanceWGs = append(s.derivedMaintenanceWGs, wait)
	s.derivedMaintenanceMu.Unlock()
}

// WaitDerivedMaintenance waits until every StartDerivedMaintenance goroutine has exited.
func (s *Store) WaitDerivedMaintenance() {
	if s == nil {
		return
	}
	s.derivedMaintenanceMu.Lock()
	s.derivedMaintenanceStopped = true
	waits := s.derivedMaintenanceWGs
	s.derivedMaintenanceWGs = nil
	s.derivedMaintenanceMu.Unlock()
	for _, wait := range waits {
		if wait != nil {
			wait()
		}
	}
}

func (s *Store) RunDerivedStartupMaintenance(ctx context.Context) error {
	if s == nil {
		return nil
	}
	return sqliterepo.RunDerivedStartupMaintenance(ctx, s.db)
}

func (s *Store) DerivedMaintenanceStatus(ctx context.Context) (sqliterepo.DerivedMaintenanceStatus, error) {
	if s == nil {
		return sqliterepo.DerivedMaintenanceStatus{Reasons: []string{}}, nil
	}
	return sqliterepo.ReadDerivedMaintenanceStatus(ctx, s.db)
}

func (s *Store) BackfillLegacyQuotaSnapshotsBatch(ctx context.Context, maxGroupSize int) (LegacyQuotaSnapshotBackfillResult, error) {
	if s == nil {
		return LegacyQuotaSnapshotBackfillResult{Completed: true}, nil
	}
	return quotasnapshot.BackfillLegacySnapshotsBatch(ctx, s.db, maxGroupSize)
}

func (s *Store) RecordLegacyQuotaSnapshotBackfillFailure(ctx context.Context, migrationErr error) error {
	if s == nil {
		return nil
	}
	return quotasnapshot.RecordLegacyBackfillFailure(ctx, s.db, migrationErr)
}

func (s *Store) SaveSetup(ctx context.Context, setup Setup) error {
	return s.Settings.SaveSetup(ctx, setup)
}

func (s *Store) LoadSetup(ctx context.Context) (Setup, bool, error) {
	return s.Settings.LoadSetup(ctx)
}

func (s *Store) SaveManagerConfig(ctx context.Context, cfg ManagerConfig) error {
	return s.Settings.SaveManagerConfig(ctx, cfg)
}

func (s *Store) SaveManagerConfigAndSetup(ctx context.Context, cfg ManagerConfig, setup Setup) error {
	return s.Settings.SaveManagerConfigAndSetup(ctx, cfg, setup)
}

func (s *Store) NormalizeLegacyConnectionStorage(ctx context.Context, cfg ManagerConfig, managerPresent bool, setup Setup, setupPresent bool) error {
	return s.Settings.NormalizeLegacyConnectionStorage(ctx, cfg, managerPresent, setup, setupPresent)
}

func (s *Store) LoadManagerConfig(ctx context.Context) (ManagerConfig, bool, error) {
	return s.Settings.LoadManagerConfig(ctx)
}

func (s *Store) PatchManagerCollectorEnabled(ctx context.Context, enabled bool) (bool, error) {
	return s.Settings.PatchManagerCollectorEnabled(ctx, enabled)
}

func (s *Store) PatchManagerCollectorConfig(ctx context.Context, patch ManagerCollectorPatch) (bool, error) {
	return s.Settings.PatchManagerCollectorConfig(ctx, patch)
}

func (s *Store) PatchManagerRetentionConfig(ctx context.Context, patch ManagerRetentionPatch) (bool, error) {
	return s.Settings.PatchManagerRetentionConfig(ctx, patch)
}

func (s *Store) PatchManagerCodexInspectionConfig(ctx context.Context, patch ManagerCodexInspectionPatch) (bool, error) {
	return s.Settings.PatchManagerCodexInspectionConfig(ctx, patch)
}

func (s *Store) SetEmbeddedRuntimeDesiredLifecycle(ctx context.Context, desired EmbeddedRuntimeDesiredLifecycle) (EmbeddedRuntimeDesiredState, error) {
	return s.Settings.SetEmbeddedRuntimeDesiredLifecycle(ctx, desired)
}

func (s *Store) SeedEmbeddedRuntimeDesiredLifecycleIfAbsent(ctx context.Context, desired EmbeddedRuntimeDesiredLifecycle) (bool, error) {
	return s.Settings.SeedEmbeddedRuntimeDesiredLifecycleIfAbsent(ctx, desired)
}

func (s *Store) LoadEmbeddedRuntimeDesiredState(ctx context.Context) (EmbeddedRuntimeDesiredState, bool, error) {
	return s.Settings.LoadEmbeddedRuntimeDesiredState(ctx)
}

func (s *Store) SaveAutomationSettings(ctx context.Context, settings AutomationSettings) (AutomationSettings, error) {
	return s.Settings.SaveAutomationSettings(ctx, settings)
}

func (s *Store) LoadAutomationSettings(ctx context.Context) (AutomationSettings, bool, error) {
	return s.Settings.LoadAutomationSettings(ctx)
}

func (s *Store) SaveAdminCredential(ctx context.Context, credential AdminCredential) error {
	return s.Settings.SaveAdminCredential(ctx, credential)
}

func (s *Store) LoadAdminCredential(ctx context.Context) (AdminCredential, bool, error) {
	return s.Settings.LoadAdminCredential(ctx)
}

func (s *Store) SaveBootstrapState(ctx context.Context, state BootstrapState) error {
	return s.Settings.SaveBootstrapState(ctx, state)
}

func (s *Store) LoadBootstrapState(ctx context.Context) (BootstrapState, bool, error) {
	return s.Settings.LoadBootstrapState(ctx)
}

func (s *Store) SaveCPAMPPluginSourceEnabled(ctx context.Context, enabled bool) error {
	return s.Settings.SaveCPAMPPluginSourceEnabled(ctx, enabled)
}

func (s *Store) LoadCPAMPPluginSourceEnabled(ctx context.Context) (bool, bool, error) {
	return s.Settings.LoadCPAMPPluginSourceEnabled(ctx)
}

func (s *Store) HasHistoricalData(ctx context.Context) (bool, error) {
	return s.Settings.HasHistoricalData(ctx)
}

func (s *Store) LoadModelPrices(ctx context.Context) (map[string]ModelPrice, error) {
	return s.ModelPrices.LoadAll(ctx)
}

func (s *Store) SaveModelPrices(ctx context.Context, prices map[string]ModelPrice) error {
	s.modelPricesMu.Lock()
	defer s.modelPricesMu.Unlock()
	return s.ModelPrices.ReplaceAll(ctx, prices)
}

func (s *Store) SaveModelPricesWithRevision(ctx context.Context, prices map[string]ModelPrice, expectedRevision string) error {
	s.modelPricesMu.Lock()
	defer s.modelPricesMu.Unlock()
	return s.ModelPrices.ReplaceAllWithRevision(ctx, prices, expectedRevision)
}

func (s *Store) UpdateModelPriceAssociation(ctx context.Context, modelID string, price ModelPrice, expected *ModelPrice) error {
	s.modelPricesMu.Lock()
	defer s.modelPricesMu.Unlock()
	return s.ModelPrices.UpdateAssociation(ctx, modelID, price, expected)
}

func (s *Store) UpsertSyncedModelPrices(ctx context.Context, prices map[string]ModelPrice) (ModelPriceSyncResult, error) {
	s.modelPricesMu.Lock()
	defer s.modelPricesMu.Unlock()
	return s.ModelPrices.UpsertSynced(ctx, prices)
}

func (s *Store) UpsertSyncedModelPricesWithWitness(ctx context.Context, prices map[string]ModelPrice, expectedBefore map[string]ModelPrice) (ModelPriceSyncResult, error) {
	s.modelPricesMu.Lock()
	defer s.modelPricesMu.Unlock()
	return s.ModelPrices.UpsertSyncedWithWitness(ctx, prices, expectedBefore)
}

// WithModelPriceSnapshot prevents model-price mutations while a service reads
// usage bands and applies the corresponding price book across multiple queries.
func (s *Store) WithModelPriceSnapshot(read func() error) error {
	s.modelPricesMu.RLock()
	defer s.modelPricesMu.RUnlock()
	return read()
}

func (s *Store) ModelUsageSummary(ctx context.Context, limit int) (ModelUsageSummary, error) {
	return s.UsageEvents.ModelUsageSummary(ctx, limit)
}

func (s *Store) LoadAPIKeyAliases(ctx context.Context) ([]APIKeyAlias, error) {
	return s.APIKeyAliases.LoadAll(ctx)
}

func (s *Store) UpsertAPIKeyAliases(ctx context.Context, aliases []APIKeyAlias) error {
	return s.APIKeyAliases.UpsertMany(ctx, aliases, nil, false)
}

func (s *Store) UpsertAPIKeyAliasesWithActiveHashes(ctx context.Context, aliases []APIKeyAlias, activeHashes []string, allowOrphanCleanup bool) error {
	return s.APIKeyAliases.UpsertMany(ctx, aliases, activeHashes, allowOrphanCleanup)
}

func (s *Store) DeleteAPIKeyAlias(ctx context.Context, apiKeyHash string) error {
	return s.APIKeyAliases.Delete(ctx, apiKeyHash)
}

func (s *Store) UpsertAccountActionCandidate(ctx context.Context, input AccountActionCandidateUpsert) (AccountActionCandidate, error) {
	return s.AccountActions.Upsert(ctx, input)
}

func (s *Store) ListAccountActionCandidates(ctx context.Context, status string, limit int) ([]AccountActionCandidate, error) {
	return s.AccountActions.List(ctx, status, limit)
}

func (s *Store) CountAccountActionCandidates(ctx context.Context, status string) (int64, error) {
	return s.AccountActions.Count(ctx, status)
}

func (s *Store) GetAccountActionCandidate(ctx context.Context, id int64) (AccountActionCandidate, bool, error) {
	return s.AccountActions.Get(ctx, id)
}

func (s *Store) UpdateAccountActionCandidateStatus(ctx context.Context, id int64, status string) (AccountActionCandidate, error) {
	return s.AccountActions.UpdateStatus(ctx, id, status)
}

func (s *Store) UpdatePendingAccountActionCandidateStatus(ctx context.Context, id int64, status string) (AccountActionCandidate, error) {
	return s.AccountActions.UpdatePendingStatus(ctx, id, status)
}

func (s *Store) RecordAccountActionCandidateFailure(ctx context.Context, id int64, reason string) error {
	return s.AccountActions.RecordFailure(ctx, id, reason)
}

func (s *Store) MarkAccountActionCandidateAutoDisabled(ctx context.Context, id int64, disabledAtMS int64) error {
	return s.AccountActions.MarkAutoDisabled(ctx, id, disabledAtMS)
}

func (s *Store) CreateCodexInspectionRun(ctx context.Context, run CodexInspectionRun) (CodexInspectionRun, error) {
	return s.CodexInspections.CreateRun(ctx, run)
}

func (s *Store) UpdateCodexInspectionRun(ctx context.Context, run CodexInspectionRun) error {
	return s.CodexInspections.UpdateRun(ctx, run)
}

func (s *Store) UpdateCodexInspectionRunProgress(ctx context.Context, run CodexInspectionRun, ownerID string) error {
	return s.CodexInspections.UpdateRunProgress(ctx, run, ownerID)
}

func (s *Store) AcquireCodexInspectionRun(ctx context.Context, run CodexInspectionRun, ownerID string, leaseDuration time.Duration) (codexinspection.AcquireRunResult, error) {
	return s.CodexInspections.AcquireRun(ctx, run, ownerID, leaseDuration)
}

func (s *Store) HeartbeatCodexInspectionRun(ctx context.Context, runID int64, ownerID string, leaseDuration time.Duration) error {
	return s.CodexInspections.HeartbeatRun(ctx, runID, ownerID, leaseDuration)
}

func (s *Store) MarkCodexInspectionRunCancelling(ctx context.Context, runID int64, ownerID string, reason string) (bool, error) {
	return s.CodexInspections.MarkRunCancelling(ctx, runID, ownerID, reason)
}

func (s *Store) FinalizeCodexInspectionRun(ctx context.Context, run CodexInspectionRun, ownerID string, finalLog *CodexInspectionLog) error {
	return s.CodexInspections.FinalizeRun(ctx, run, ownerID, finalLog)
}

func (s *Store) ForceFinalizeCodexInspectionRun(ctx context.Context, run CodexInspectionRun, ownerID string, finalLog *CodexInspectionLog) error {
	return s.CodexInspections.ForceFinalizeRun(ctx, run, ownerID, finalLog)
}

func (s *Store) GetActiveCodexInspectionLease(ctx context.Context, nowMS int64) (CodexInspectionLease, bool, error) {
	return s.CodexInspections.GetActiveLease(ctx, nowMS)
}

func (s *Store) RecoverStaleCodexInspectionRuns(ctx context.Context, nowMS int64, reason string) ([]CodexInspectionRun, error) {
	return s.CodexInspections.RecoverStaleRuns(ctx, nowMS, reason)
}

func (s *Store) GetLatestCodexInspectionRunByTriggerType(ctx context.Context, triggerType string) (CodexInspectionRun, bool, error) {
	return s.CodexInspections.GetLatestRunByTriggerType(ctx, triggerType)
}

func (s *Store) InsertCodexInspectionResult(ctx context.Context, result CodexInspectionResult) (CodexInspectionResult, error) {
	return s.CodexInspections.InsertResult(ctx, result)
}

func (s *Store) InsertCodexInspectionLog(ctx context.Context, entry CodexInspectionLog) (CodexInspectionLog, error) {
	return s.CodexInspections.InsertLog(ctx, entry)
}

func (s *Store) ListCodexInspectionRuns(ctx context.Context, limit int) ([]CodexInspectionRun, error) {
	return s.CodexInspections.ListRuns(ctx, limit)
}

func (s *Store) GetCodexInspectionRun(ctx context.Context, id int64) (CodexInspectionRun, bool, error) {
	return s.CodexInspections.GetRun(ctx, id)
}

func (s *Store) GetLatestCodexInspectionRunByTrigger(ctx context.Context, triggerType, triggerKey string) (CodexInspectionRun, bool, error) {
	return s.CodexInspections.GetLatestRunByTrigger(ctx, triggerType, triggerKey)
}

func (s *Store) ListCodexInspectionResults(ctx context.Context, runID int64) ([]CodexInspectionResult, error) {
	return s.CodexInspections.ListResults(ctx, runID)
}

func (s *Store) ListCodexInspectionLogs(ctx context.Context, runID int64) ([]CodexInspectionLog, error) {
	return s.CodexInspections.ListLogs(ctx, runID)
}

func (s *Store) ListCodexInspectionDisableOwnership(ctx context.Context) ([]CodexInspectionDisableOwnership, error) {
	return s.CodexInspections.ListDisableOwnership(ctx)
}

func (s *Store) UpsertCodexInspectionDisableOwnership(ctx context.Context, item CodexInspectionDisableOwnership) error {
	return s.CodexInspections.UpsertDisableOwnership(ctx, item)
}

func (s *Store) UpsertCodexInspectionDisableOwnerships(ctx context.Context, items []CodexInspectionDisableOwnership) error {
	return s.CodexInspections.UpsertDisableOwnerships(ctx, items)
}

func (s *Store) DeleteCodexInspectionDisableOwnership(ctx context.Context, target model.CodexInspectionDisableOwnershipTarget) error {
	return s.CodexInspections.DeleteDisableOwnership(ctx, target)
}

func (s *Store) RevokeCodexInspectionDisableOwnership(ctx context.Context, targets []model.CodexInspectionDisableOwnershipTarget, clearAll bool) ([]CodexInspectionDisableOwnership, error) {
	return s.CodexInspections.RevokeDisableOwnership(ctx, targets, clearAll)
}

func (s *Store) RestoreCodexInspectionDisableOwnership(ctx context.Context, items []CodexInspectionDisableOwnership) error {
	return s.CodexInspections.RestoreDisableOwnership(ctx, items)
}

func (s *Store) InsertEvents(ctx context.Context, events []usage.Event) (InsertResult, error) {
	return s.UsageEvents.InsertBatch(ctx, events)
}

func (s *Store) ExistingUsageEventHashes(ctx context.Context, hashes []string) (map[string]struct{}, error) {
	return s.UsageEvents.ExistingEventHashes(ctx, hashes)
}

func (s *Store) UsageCacheAccountingMigrationState(ctx context.Context) (DataMigrationState, error) {
	state, found, err := s.DataMigrations.UsageCacheAccountingState(ctx)
	if err != nil {
		return DataMigrationState{}, err
	}
	if found {
		return state, nil
	}
	return DataMigrationState{
		Name:   datamigration.UsageCacheAccountingMigrationName,
		Status: datamigration.StatusDiscovering,
	}, nil
}

func (s *Store) DiscoverUsageCacheAccounting(ctx context.Context) (DataMigrationState, error) {
	return s.DataMigrations.DiscoverUsageCacheAccounting(ctx)
}

func (s *Store) RunUsageCacheAccountingBatch(ctx context.Context, batchSize int) (DataMigrationBatchResult, error) {
	return s.DataMigrations.RunUsageCacheAccountingBatch(ctx, batchSize)
}

func (s *Store) RecordUsageCacheAccountingFailure(ctx context.Context, migrationErr error) error {
	return s.DataMigrations.RecordUsageCacheAccountingFailure(ctx, migrationErr)
}

func (s *Store) UsageCacheAccountingMigrationReady(ctx context.Context) (bool, error) {
	state, err := s.UsageCacheAccountingMigrationState(ctx)
	if err != nil {
		return false, err
	}
	return state.Status == datamigration.StatusCompleted, nil
}

func (s *Store) CatchUpUsageHourlyAggregate(ctx context.Context, limit int, nowMS int64) (UsageHourlyAggregateCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageHourlyAggregateCatchUpResult{}, err
	}
	if !ready {
		return UsageHourlyAggregateCatchUpResult{Pending: true}, nil
	}
	return s.UsageAggregates.CatchUp(ctx, limit, nowMS)
}

func (s *Store) RecordUsageHourlyAggregateFailure(ctx context.Context, aggregateErr error, nowMS int64) error {
	return s.UsageAggregates.RecordFailure(ctx, aggregateErr, nowMS)
}

func (s *Store) UsageHourlyAggregateState(ctx context.Context) (UsageHourlyAggregateState, error) {
	return s.UsageAggregates.State(ctx)
}

func (s *Store) UsageHourlyAggregateRows(ctx context.Context, filter UsageHourlyAggregateFilter) ([]UsageHourlyAggregateRow, UsageHourlyAggregateState, bool, error) {
	return s.UsageAggregates.LoadRows(ctx, filter)
}

func (s *Store) RepairUsageHourlyAggregateIdentity(
	ctx context.Context,
	options UsageHourlyIdentityRepairOptions,
) (UsageHourlyIdentityRepairResult, error) {
	return s.UsageAggregates.RepairHourlyIdentity(ctx, options)
}

func (s *Store) ActiveUsageArchiveRun(ctx context.Context) (UsageArchiveRun, bool, error) {
	return s.UsageArchives.ActiveRun(ctx)
}

func (s *Store) ListUsageArchiveRuns(ctx context.Context, filter UsageArchiveRunListFilter) (UsageArchiveRunListResult, error) {
	return s.UsageArchives.ListRuns(ctx, filter)
}

func (s *Store) UsageMaintenanceLock(ctx context.Context) (UsageMaintenanceLock, bool, error) {
	return s.UsageArchives.MaintenanceLock(ctx)
}

func (s *Store) UsageMaintenanceCounts(ctx context.Context) (UsageMaintenanceCounts, error) {
	return s.UsageArchives.MaintenanceCounts(ctx)
}

func (s *Store) SQLitePageStats(ctx context.Context) (SQLitePageStats, error) {
	return sqliterepo.ReadPageStats(ctx, s.db)
}

func (s *Store) CatchUpUsagePricing(ctx context.Context, limit int, nowMS int64) (UsagePricingCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsagePricingCatchUpResult{}, err
	}
	if !ready {
		return UsagePricingCatchUpResult{Pending: true}, nil
	}
	result, err := s.UsagePricing.CatchUp(ctx, limit, nowMS)
	if err != nil && errors.Is(err, usagepricing.ErrRetainedPricingHistoryIncomplete) {
		return result, fmt.Errorf("%w: %w", ErrUsagePricingCoverageIncomplete, err)
	}
	return result, err
}

func (s *Store) RecordUsagePricingFailure(ctx context.Context, rollupErr error, nowMS int64) error {
	return s.UsagePricing.RecordFailure(ctx, rollupErr, nowMS)
}
func (s *Store) CatchUpUsageAnalyticsCube(ctx context.Context, limit int, nowMS int64) (UsageAnalyticsCubeCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageAnalyticsCubeCatchUpResult{}, err
	}
	if !ready {
		return UsageAnalyticsCubeCatchUpResult{Pending: true}, nil
	}
	return s.UsageCube.CatchUp(ctx, limit, nowMS)
}

func (s *Store) RecordUsageAnalyticsCubeFailure(ctx context.Context, cubeErr error, nowMS int64) error {
	return s.UsageCube.RecordFailure(ctx, cubeErr, nowMS)
}

func (s *Store) UsageAnalyticsCubeState(ctx context.Context) (UsageAnalyticsCubeState, error) {
	return s.UsageCube.State(ctx)
}

func (s *Store) QueryUsageAnalyticsCubeRange(ctx context.Context, filter UsageAnalyticsCubeFilter) (UsageAnalyticsCubeRangeResult, error) {
	return s.UsageCube.QueryRange(ctx, filter)
}

func (s *Store) CatchUpIdentityProjection(ctx context.Context, limit int, nowMS int64) (identityprojectionports.CatchUpResult, error) {
	if s == nil || s.IdentityProjections == nil {
		return identityprojectionports.CatchUpResult{}, nil
	}
	return s.IdentityProjections.CatchUp(ctx, limit, nowMS)
}

func (s *Store) CatchUpUsageMonitoringStats(ctx context.Context, limit int, nowMS int64) (UsageMonitoringCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageMonitoringCatchUpResult{}, err
	}
	if !ready {
		return UsageMonitoringCatchUpResult{Pending: true}, nil
	}
	return s.UsageMonitoring.CatchUpStats(ctx, limit, nowMS)
}

func (s *Store) CatchUpUsageMonitoringProjection(ctx context.Context, limit int, nowMS int64) (UsageMonitoringCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageMonitoringCatchUpResult{}, err
	}
	if !ready {
		return UsageMonitoringCatchUpResult{Pending: true}, nil
	}
	return s.UsageMonitoring.CatchUpProjection(ctx, limit, nowMS)
}

func (s *Store) CatchUpUsageMonitoringMetadata(ctx context.Context, limit int, nowMS int64) (UsageMonitoringCatchUpResult, error) {
	return s.UsageMonitoring.CatchUpMetadata(ctx, limit, nowMS)
}

func (s *Store) CatchUpCodexLegacyIdentityEvidence(ctx context.Context, limit int, nowMS int64) (UsageMonitoringCatchUpResult, error) {
	return s.UsageMonitoring.CatchUpCodexLegacyIdentityEvidence(ctx, limit, nowMS)
}

func (s *Store) RecordUsageMonitoringFailure(ctx context.Context, rollupName string, rollupErr error, nowMS int64) error {
	return s.UsageMonitoring.RecordFailure(ctx, rollupName, rollupErr, nowMS)
}

func (s *Store) UsageMonitoringState(ctx context.Context, rollupName string) (UsageMonitoringState, error) {
	return s.UsageMonitoring.State(ctx, rollupName)
}

func (s *Store) UsageMonitoringAggregate(ctx context.Context, filter AnalyticsFilter) (Aggregate, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAggregate(ctx, filter)
}

func (s *Store) UsageMonitoringModelStats(ctx context.Context, filter AnalyticsFilter) ([]ModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadModelStats(ctx, filter)
}

func (s *Store) UsageMonitoringModelStatsForPricing(ctx context.Context, filter AnalyticsFilter) ([]ModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadModelStatsForPricing(ctx, filter)
}

func (s *Store) UsageMonitoringAccountStats(ctx context.Context, filter AnalyticsFilter) ([]AccountModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAccountStats(ctx, filter)
}

func (s *Store) UsageMonitoringAccountStatsForPricing(ctx context.Context, filter AnalyticsFilter) ([]AccountModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAccountStatsForPricing(ctx, filter)
}

func (s *Store) UsageMonitoringAccountWindowStats(ctx context.Context, windows []AccountWindowUsageQuery) ([]AccountWindowModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAccountWindowStats(ctx, windows)
}

func (s *Store) UsageMonitoringAPIKeyStats(ctx context.Context, filter AnalyticsFilter) ([]APIKeyModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAPIKeyStats(ctx, filter)
}

func (s *Store) UsageMonitoringAPIKeyStatsForPricing(ctx context.Context, filter AnalyticsFilter) ([]APIKeyModelStat, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadAPIKeyStatsForPricing(ctx, filter)
}

func (s *Store) UsageMonitoringFilterOptions(ctx context.Context, filter AnalyticsFilter) (FilterOptionValues, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadFilterOptions(ctx, filter)
}

func (s *Store) UsageMonitoringFilterSelectors(ctx context.Context, filter AnalyticsFilter) (FilterSelectorValues, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadFilterSelectors(ctx, filter)
}

func (s *Store) UsageMonitoringEventsCount(ctx context.Context, filter AnalyticsFilter) (int64, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadEventsCount(ctx, filter)
}

func (s *Store) UsageMonitoringEventsPage(ctx context.Context, filter AnalyticsFilter, beforeMS, beforeID int64, limit int) (EventsPage, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadEventsPage(ctx, filter, beforeMS, beforeID, limit)
}

func (s *Store) UsageMonitoringHeaderSnapshots(ctx context.Context, sinceMS int64, limit int) ([]HeaderSnapshot, UsageMonitoringState, bool, error) {
	return s.UsageMonitoring.LoadHeaderSnapshots(ctx, sinceMS, limit)
}

func (s *Store) UsagePricingState(ctx context.Context) (UsagePricingState, error) {
	return s.UsagePricing.State(ctx)
}

func (s *Store) UsagePricingHourlyRows(ctx context.Context, filter UsagePricingHourlyFilter) ([]UsagePricingHourlyRow, UsagePricingState, bool, error) {
	return s.UsagePricing.LoadHourlyRows(ctx, filter)
}

func (s *Store) LoadUsageHourlyPricingSnapshot(
	ctx context.Context,
	aggregateFilter UsageHourlyAggregateFilter,
	pricingFilter UsagePricingHourlyFilter,
) (UsageHourlyPricingSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return UsageHourlyPricingSnapshot{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if aggregateFilter.LeftEdgeDeleted || aggregateFilter.RightEdgeDeleted {
		const hourMS = int64(time.Hour / time.Millisecond)
		if aggregateFilter.LeftEdgeDeleted {
			toMS := min((aggregateFilter.FromMS/hourMS+1)*hourMS, aggregateFilter.ToMS)
			if err := usageprojection.VerifyRetainedEdgeTx(ctx, tx, aggregateFilter.FromMS, toMS); err != nil {
				if errors.Is(err, usageprojection.ErrRetainedCoverageIncomplete) {
					return UsageHourlyPricingSnapshot{
						CoverageDiagnostic: UsagePricingCoverageDiagnostic{
							Reason:         "retained_edge_incomplete",
							AffectedFromMS: aggregateFilter.FromMS,
							AffectedToMS:   toMS,
						},
					}, fmt.Errorf("%w: %v", ErrUsagePricingCoverageIncomplete, err)
				}
				return UsageHourlyPricingSnapshot{}, err
			}
		}
		if aggregateFilter.RightEdgeDeleted {
			fromMS := max(aggregateFilter.ToMS/hourMS*hourMS, aggregateFilter.FromMS)
			if err := usageprojection.VerifyRetainedEdgeTx(ctx, tx, fromMS, aggregateFilter.ToMS); err != nil {
				if errors.Is(err, usageprojection.ErrRetainedCoverageIncomplete) {
					return UsageHourlyPricingSnapshot{
						CoverageDiagnostic: UsagePricingCoverageDiagnostic{
							Reason:         "retained_edge_incomplete",
							AffectedFromMS: fromMS,
							AffectedToMS:   aggregateFilter.ToMS,
						},
					}, fmt.Errorf("%w: %v", ErrUsagePricingCoverageIncomplete, err)
				}
				return UsageHourlyPricingSnapshot{}, err
			}
		}
	}

	aggregateRows, aggregateState, aggregateAvailable, err := s.UsageAggregates.LoadRowsTx(ctx, tx, aggregateFilter)
	if err != nil {
		return UsageHourlyPricingSnapshot{}, err
	}
	pricingRows, pricingState, pricingAvailable, pricingErr := s.UsagePricing.LoadHourlyRowsTx(ctx, tx, pricingFilter)
	if pricingErr != nil {
		if aggregateAvailable {
			return UsageHourlyPricingSnapshot{}, fmt.Errorf("%w: pricing hourly rollup query: %w", ErrUsagePricingRecoveryFailed, pricingErr)
		}
		return UsageHourlyPricingSnapshot{}, pricingErr
	}
	if aggregateAvailable && (!pricingAvailable || !hourlyPricingCoverageMatches(aggregateRows, pricingRows)) {
		recoveredRows, recoverErr := s.UsagePricing.LoadHourlyRowsFromEventsTx(ctx, tx, pricingFilter)
		if recoverErr != nil {
			if errors.Is(recoverErr, ErrUsagePricingCoverageIncomplete) {
				return UsageHourlyPricingSnapshot{
					AggregateRows:      aggregateRows,
					AggregateState:     aggregateState,
					AggregateAvailable: aggregateAvailable,
					PricingState:       pricingState,
					PricingAvailable:   false,
					CoverageDiagnostic: diagnoseHourlyPricingCoverage(aggregateRows, nil),
				}, recoverErr
			}
			return UsageHourlyPricingSnapshot{}, fmt.Errorf("%w: retained event query: %w", ErrUsagePricingRecoveryFailed, recoverErr)
		}
		if !hourlyPricingCoverageMatches(aggregateRows, recoveredRows) {
			diagnosticRows := recoveredRows
			if len(diagnosticRows) == 0 && pricingAvailable && len(pricingRows) > 0 {
				diagnosticRows = pricingRows
			}
			return UsageHourlyPricingSnapshot{
				AggregateRows:      aggregateRows,
				AggregateState:     aggregateState,
				AggregateAvailable: aggregateAvailable,
				PricingState:       pricingState,
				PricingAvailable:   false,
				CoverageDiagnostic: diagnoseHourlyPricingCoverage(aggregateRows, diagnosticRows),
			}, ErrUsagePricingCoverageIncomplete
		}
		pricingRows = recoveredRows
		pricingAvailable = true
	}
	prices, err := s.ModelPrices.LoadAllTx(ctx, tx)
	if err != nil {
		return UsageHourlyPricingSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return UsageHourlyPricingSnapshot{}, err
	}
	return UsageHourlyPricingSnapshot{
		AggregateRows:      aggregateRows,
		AggregateState:     aggregateState,
		AggregateAvailable: aggregateAvailable,
		PricingRows:        pricingRows,
		PricingState:       pricingState,
		PricingAvailable:   pricingAvailable,
		Prices:             prices,
	}, nil
}

func (s *Store) UsagePricingAccountRows(ctx context.Context, accountKeys []string) ([]UsagePricingAccountRow, UsagePricingState, bool, error) {
	return s.UsagePricing.LoadAccountRows(ctx, accountKeys)
}

func (s *Store) LoadUsagePricingAccountSnapshot(ctx context.Context, accountKeys []string) (UsagePricingAccountSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return UsagePricingAccountSnapshot{}, err
	}
	defer func() { _ = tx.Rollback() }()
	coreRows, err := s.UsageRollups.AccountHistoryRowsTx(ctx, tx, accountKeys)
	if err != nil {
		return UsagePricingAccountSnapshot{}, err
	}
	rows, state, available, err := s.UsagePricing.LoadAccountRowsTx(ctx, tx, accountKeys)
	if err != nil {
		return UsagePricingAccountSnapshot{}, err
	}
	if !available {
		rows = nil
	}

	incomplete := accountPricingCoverageIncompleteKeys(coreRows, rows)
	if len(incomplete) > 0 {
		recoveryKeys := make([]string, 0, len(incomplete))
		for key := range incomplete {
			recoveryKeys = append(recoveryKeys, key)
		}
		recoveredRows, recoveryErr := s.UsagePricing.LoadAccountRowsFromEventsTx(ctx, tx, recoveryKeys)
		if recoveryErr != nil {
			return UsagePricingAccountSnapshot{}, recoveryErr
		}

		recoveryCoreRows := make([]AccountHistoryRollupRow, 0, len(coreRows))
		for _, row := range coreRows {
			if _, needsRecovery := incomplete[row.AccountKey]; needsRecovery {
				recoveryCoreRows = append(recoveryCoreRows, row)
			}
		}
		stillIncomplete := accountPricingCoverageIncompleteKeys(recoveryCoreRows, recoveredRows)

		completeRows := make([]UsagePricingAccountRow, 0, len(rows)+len(recoveredRows))
		for _, row := range rows {
			if _, needsRecovery := incomplete[row.AccountKey]; !needsRecovery {
				completeRows = append(completeRows, row)
			}
		}
		for _, row := range recoveredRows {
			if _, unresolved := stillIncomplete[row.AccountKey]; !unresolved {
				completeRows = append(completeRows, row)
			}
		}
		rows = completeRows
		incomplete = stillIncomplete
	}
	available = len(incomplete) == 0

	prices, err := s.ModelPrices.LoadAllTx(ctx, tx)
	if err != nil {
		return UsagePricingAccountSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return UsagePricingAccountSnapshot{}, err
	}
	return UsagePricingAccountSnapshot{
		CoreRows:                     coreRows,
		Rows:                         rows,
		State:                        state,
		Available:                    available,
		PricingIncompleteAccountKeys: incomplete,
		Prices:                       prices,
	}, nil
}

type HistoryEvidenceRollupQuery struct {
	QueryIndex          int
	AccountKey          string
	AuthFile            string
	AuthIndex           string
	ExactProvider       string
	HistoryKey          string
	OldFirstMS          int64
	OldLastMS           int64
	ExcludedAccountKeys []string
}

type HistoryEvidenceRollupResult struct {
	RowsByQueryIndex map[int][]UsagePricingAccountRow
	FallbackIndices  []int
}

// LoadHistoryEvidencePricingRows serves full-era history-link totals from
// pre-aggregated pricing rollups only when the same read snapshot proves exact
// row-set equality R == H:
//   - no deleted archives exist (so rollups, projection, and live usage_events cover identical rows),
//   - account_history rollup, pricing rollup, and monitoring projection are caught up to latestEventID,
//   - |R| == coreCalls == oldCalls == |H| (from the active revision-fenced link),
//   - |R ∩ H| == oldCalls via ExactHistoryEventMatchSQL over usage_monitoring_event_projection_v1
//     for account_key = q.AccountKey within [OldFirstMS, OldLastMS].
//
// Since R and H are finite sets with |R| = |H| = |R ∩ H|, R == H is exact.
// Any query that cannot prove R == H falls back to the raw MergeHistoryAccountWindowStats path.
func (s *Store) LoadHistoryEvidencePricingRows(
	ctx context.Context,
	queries []HistoryEvidenceRollupQuery,
) (HistoryEvidenceRollupResult, error) {
	result := HistoryEvidenceRollupResult{
		RowsByQueryIndex: make(map[int][]UsagePricingAccountRow, len(queries)),
	}
	if len(queries) == 0 {
		return result, nil
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HistoryEvidenceRollupResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var checkpointLastID, latestEventID int64
	if err := tx.QueryRowContext(ctx,
		`select coalesce((select last_event_id from usage_rollup_checkpoints where name = 'account_history'), 0),
			coalesce((select max(id) from usage_events), 0)`).Scan(&checkpointLastID, &latestEventID); err != nil {
		return HistoryEvidenceRollupResult{}, err
	}
	rollupCaughtUp := checkpointLastID >= latestEventID

	var projStatus string
	var projCoverageID int64
	projErr := tx.QueryRowContext(ctx,
		`select status, coverage_event_id from usage_monitoring_rollup_state where rollup_name = ?`,
		usagemonitoring.ProjectionRollupName,
	).Scan(&projStatus, &projCoverageID)
	projectionCaughtUp := projErr == nil && projStatus == "ready" && projCoverageID >= latestEventID
	if projErr != nil && !errors.Is(projErr, sql.ErrNoRows) {
		return HistoryEvidenceRollupResult{}, projErr
	}

	var hasDeletedArchive int
	if err := tx.QueryRowContext(ctx, `with recursive runs(run_id) as (
		select min(run_id) from usage_archive_event_refs
		union all
		select (select min(run_id) from usage_archive_event_refs where run_id > runs.run_id)
		from runs
		where run_id is not null
	)
	select exists (
		select 1 from runs
		where run_id is not null
			and exists (
				select 1 from usage_archive_event_refs archived
				where archived.run_id = runs.run_id
					and archived.raw_deleted_at_ms is not null
			)
	)`).Scan(&hasDeletedArchive); err != nil {
		return HistoryEvidenceRollupResult{}, err
	}

	exactProjMatchSQL := `select count(*)
		from usage_monitoring_event_projection_v1 p
		where p.account_key = ?
			and p.timestamp_ms >= ? and p.timestamp_ms <= ?
			and ` + usageevent.ExactHistoryEventMatchSQL("p.", "?", "?", "?")

	const fileIndexPrefix = "usage-account-history:3:file-index:"
	for _, q := range queries {
		var oldCalls, oldTokens int64
		fenceErr := tx.QueryRowContext(ctx, `select c.old_calls, c.old_tokens
			from upgrade_credential_history_links l
			join upgrade_credential_autolink_candidates c on c.id = l.candidate_id
			join upgrade_credential_autolink_runs r on r.file collate binary = ?
			where c.pair_key = ? and c.old_first_ms = ? and c.old_last_ms = ?
				and l.status = 'active' and json_extract(c.evidence, '$.Version') = 1
				and json_extract(c.evidence, '$.UsageRevision') = r.usage_revision
				and json_extract(c.evidence, '$.BindingRevision') = r.binding_revision
			limit 1`,
			q.AuthFile, q.HistoryKey, q.OldFirstMS, q.OldLastMS,
		).Scan(&oldCalls, &oldTokens)
		if errors.Is(fenceErr, sql.ErrNoRows) {
			// Link is revoked or revision-stale in this snapshot: zero rows, no fallback.
			result.RowsByQueryIndex[q.QueryIndex] = nil
			continue
		}
		if fenceErr != nil {
			return HistoryEvidenceRollupResult{}, fenceErr
		}

		excluded := false
		for _, key := range q.ExcludedAccountKeys {
			if key == q.AccountKey {
				excluded = true
				break
			}
		}
		if !rollupCaughtUp || !projectionCaughtUp || hasDeletedArchive != 0 ||
			oldCalls <= 0 || excluded || q.ExactProvider == "" ||
			!strings.HasPrefix(q.AccountKey, fileIndexPrefix) {
			result.FallbackIndices = append(result.FallbackIndices, q.QueryIndex)
			continue
		}

		coreRows, err := s.UsageRollups.AccountHistoryRowsTx(ctx, tx, []string{q.AccountKey})
		if err != nil {
			return HistoryEvidenceRollupResult{}, err
		}
		var coreCalls, coreTokens, coreFirstMS, coreLastMS int64
		for _, row := range coreRows {
			coreCalls += row.Calls
			coreTokens += row.TotalTokens
			if coreFirstMS == 0 || (row.FirstSeenMS > 0 && row.FirstSeenMS < coreFirstMS) {
				coreFirstMS = row.FirstSeenMS
			}
			if row.LastSeenMS > coreLastMS {
				coreLastMS = row.LastSeenMS
			}
		}
		if coreCalls != oldCalls || coreTokens != oldTokens ||
			coreFirstMS != q.OldFirstMS || coreLastMS != q.OldLastMS {
			result.FallbackIndices = append(result.FallbackIndices, q.QueryIndex)
			continue
		}

		pricingRows, _, pricingAvailable, err := s.UsagePricing.LoadAccountRowsTx(ctx, tx, []string{q.AccountKey})
		if err != nil {
			return HistoryEvidenceRollupResult{}, err
		}
		if !pricingAvailable || len(accountPricingCoverageIncompleteKeys(coreRows, pricingRows)) > 0 {
			result.FallbackIndices = append(result.FallbackIndices, q.QueryIndex)
			continue
		}

		var matchedInR int64
		if err := tx.QueryRowContext(ctx, exactProjMatchSQL,
			q.AccountKey, q.OldFirstMS, q.OldLastMS,
			q.AuthFile, strings.ToLower(strings.TrimSpace(q.AuthIndex)), q.ExactProvider,
		).Scan(&matchedInR); err != nil {
			return HistoryEvidenceRollupResult{}, err
		}
		if matchedInR != oldCalls {
			result.FallbackIndices = append(result.FallbackIndices, q.QueryIndex)
			continue
		}

		result.RowsByQueryIndex[q.QueryIndex] = pricingRows
	}

	if err := tx.Commit(); err != nil {
		return HistoryEvidenceRollupResult{}, err
	}
	return result, nil
}

func (s *Store) CatchUpAccountHistoryRollups(ctx context.Context, limit int, nowMS int64) (UsageRollupCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageRollupCatchUpResult{}, err
	}
	if !ready {
		return UsageRollupCatchUpResult{Pending: true}, nil
	}
	return s.UsageRollups.CatchUpAccountHistory(ctx, limit, nowMS)
}

func (s *Store) CatchUpDashboardHourlyRollups(ctx context.Context, limit int, nowMS int64) (UsageRollupCatchUpResult, error) {
	ready, err := s.UsageCacheAccountingMigrationReady(ctx)
	if err != nil {
		return UsageRollupCatchUpResult{}, err
	}
	if !ready {
		return UsageRollupCatchUpResult{Pending: true}, nil
	}
	return s.UsageRollups.CatchUpDashboardHourly(ctx, limit, nowMS)
}

func (s *Store) AccountHistoryRollupCheckpoint(ctx context.Context) (UsageRollupCheckpoint, error) {
	return s.UsageRollups.Checkpoint(ctx, usagerollup.AccountHistoryCheckpointName)
}

func (s *Store) DashboardHourlyRollupCheckpoint(ctx context.Context) (UsageRollupCheckpoint, error) {
	return s.UsageRollups.Checkpoint(ctx, usagerollup.DashboardHourlyCheckpointName)
}

func (s *Store) LatestUsageEventID(ctx context.Context) (int64, error) {
	return s.UsageRollups.LatestEventID(ctx)
}

func (s *Store) AccountHistoryRollupRows(ctx context.Context, accountKeys []string) ([]AccountHistoryRollupRow, error) {
	return s.UsageRollups.AccountHistoryRows(ctx, accountKeys)
}

func (s *Store) RecentAccountRequests(ctx context.Context, targets []LatestAccountRequestQuery, limit int) ([]LatestAccountRequest, error) {
	return s.UsageEvents.RecentAccountRequests(ctx, targets, limit)
}

func (s *Store) RecentAccountRequestBuckets(
	ctx context.Context,
	targets []LatestAccountRequestQuery,
	fromMS, toMS, bucketMS int64,
) ([]AccountRecentBucketRow, error) {
	return s.UsageEvents.RecentAccountRequestBuckets(ctx, targets, fromMS, toMS, bucketMS)
}

func (s *Store) DashboardHourlyRollupRows(ctx context.Context, fromMS, toMS int64) ([]DashboardHourlyRollupRow, error) {
	return s.UsageRollups.DashboardHourlyRows(ctx, fromMS, toMS)
}

func (s *Store) DashboardHourlyRollupModelRows(ctx context.Context, fromMS, toMS int64) ([]DashboardHourlyRollupRow, error) {
	return s.UsageRollups.DashboardHourlyModelRows(ctx, fromMS, toMS)
}

func (s *Store) DashboardDailyRollupRows(ctx context.Context, fromMS, toMS int64) ([]DashboardHourlyRollupRow, error) {
	return s.UsageRollups.DashboardDailyRows(ctx, fromMS, toMS)
}

func AccountHistoryKey(accountSnapshot, authLabelSnapshot, source, authIndex string) string {
	return usagerollup.AccountKey(accountSnapshot, authLabelSnapshot, source, authIndex)
}

func (s *Store) UpsertQuotaCooldown(ctx context.Context, cooldown QuotaCooldownUpsert) (QuotaCooldown, error) {
	return s.QuotaCooldowns.UpsertActive(ctx, cooldown)
}

func (s *Store) ListDueQuotaCooldowns(ctx context.Context, nowMS int64, limit int) ([]QuotaCooldown, error) {
	return s.QuotaCooldowns.ListDue(ctx, nowMS, limit)
}

func (s *Store) MarkQuotaCooldownRecovered(ctx context.Context, id int64, expectedUpdatedAtMS int64, recoveredAtMS int64) error {
	return s.QuotaCooldowns.MarkRecovered(ctx, id, expectedUpdatedAtMS, recoveredAtMS)
}

func (s *Store) MarkQuotaCooldownSkipped(ctx context.Context, id int64, expectedUpdatedAtMS int64, reason string) error {
	return s.QuotaCooldowns.MarkSkipped(ctx, id, expectedUpdatedAtMS, reason)
}

func (s *Store) ClaimQuotaCooldownRecovery(ctx context.Context, id int64, expectedUpdatedAtMS int64, reason string) (int64, error) {
	return s.QuotaCooldowns.ClaimRecovery(ctx, id, expectedUpdatedAtMS, reason)
}

func (s *Store) MarkQuotaCooldownClaimedRecovered(ctx context.Context, id int64, claimedUpdatedAtMS int64, recoveredAtMS int64) error {
	return s.QuotaCooldowns.MarkClaimedRecovered(ctx, id, claimedUpdatedAtMS, recoveredAtMS)
}

func (s *Store) MarkQuotaCooldownClaimedSkipped(ctx context.Context, id int64, claimedUpdatedAtMS int64, reason string) error {
	return s.QuotaCooldowns.MarkClaimedSkipped(ctx, id, claimedUpdatedAtMS, reason)
}

func (s *Store) ReopenQuotaCooldownClaim(ctx context.Context, id int64, claimedUpdatedAtMS int64, reason string) error {
	return s.QuotaCooldowns.ReopenClaim(ctx, id, claimedUpdatedAtMS, reason)
}

func (s *Store) RecordQuotaCooldownFailure(ctx context.Context, id int64, reason string) error {
	return s.QuotaCooldowns.RecordFailure(ctx, id, reason)
}

func (s *Store) AddDeadLetter(ctx context.Context, payload string, parseErr error) error {
	return s.DeadLetters.Insert(ctx, payload, parseErr.Error())
}

func (s *Store) DeadLetterExistsSince(ctx context.Context, payload string, parseErr error, sinceMS int64) (bool, error) {
	if parseErr == nil {
		return s.DeadLetters.ExistsSince(ctx, payload, "", sinceMS)
	}
	return s.DeadLetters.ExistsSince(ctx, payload, parseErr.Error(), sinceMS)
}

func (s *Store) DeadLetterMaxID(ctx context.Context) (int64, error) {
	return s.DeadLetters.MaxID(ctx)
}

func (s *Store) DeadLetterExistsAfterID(ctx context.Context, afterID int64, payload string, parseErr error) (bool, error) {
	if parseErr == nil {
		return s.DeadLetters.ExistsAfterID(ctx, afterID, payload, "")
	}
	return s.DeadLetters.ExistsAfterID(ctx, afterID, payload, parseErr.Error())
}

func (s *Store) RecentEvents(ctx context.Context, limit int) ([]usage.Event, error) {
	return s.UsageEvents.ListRecent(ctx, limit)
}

func (s *Store) BackfillUsageResponseMetadata(ctx context.Context, batchLimit int) (int, error) {
	return s.UsageEvents.BackfillResponseMetadata(ctx, batchLimit)
}

func (s *Store) UsageResponseMetadataBackfillPending(ctx context.Context) (bool, error) {
	return s.UsageEvents.ResponseMetadataBackfillPending(ctx)
}
func (s *Store) BackfillUsageClassification(ctx context.Context, batchLimit int) (UsageClassificationBackfillResult, error) {
	return s.UsageEvents.BackfillClassification(ctx, batchLimit)
}

func (s *Store) Counts(ctx context.Context) (events int64, deadLetters int64, err error) {
	events, err = s.UsageEvents.Count(ctx)
	if err != nil {
		return 0, 0, err
	}
	deadLetters, err = s.DeadLetters.Count(ctx)
	if err != nil {
		return 0, 0, err
	}
	return events, deadLetters, nil
}

func (s *Store) ExportJSONL(ctx context.Context) ([]byte, error) {
	var output bytes.Buffer
	if err := s.WriteExportJSONL(ctx, &output, 0); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (s *Store) WriteCompatibleUsage(ctx context.Context, writer io.Writer, limit int) error {
	return s.UsageEvents.WriteCompatibleUsage(ctx, writer, limit)
}

func (s *Store) WriteExportJSONL(ctx context.Context, writer io.Writer, limit int) error {
	return s.UsageEvents.WriteExportJSONL(ctx, writer, limit)
}

func (s *Store) WriteFullExportJSONL(ctx context.Context, writer io.Writer) error {
	return s.UsageEvents.WriteFullExportJSONL(ctx, writer)
}

// AggregateBetween computes summary metrics over [fromMs, toMs).
func (s *Store) AggregateBetween(ctx context.Context, fromMs, toMs int64) (Aggregate, error) {
	return s.UsageEvents.AggregateBetween(ctx, fromMs, toMs)
}

// TopModelsBetween returns the most active models ordered by call count.
func (s *Store) TopModelsBetween(ctx context.Context, fromMs, toMs int64, limit int) ([]ModelStat, error) {
	return s.UsageEvents.TopModelsBetween(ctx, fromMs, toMs, limit)
}

// ModelStatsBetween returns per-model totals for all models in a window.
func (s *Store) ModelStatsBetween(ctx context.Context, fromMs, toMs int64) ([]ModelStat, error) {
	return s.UsageEvents.ModelStatsBetween(ctx, fromMs, toMs)
}

// RecentFailuresBetween returns the most recent failed events in window.
func (s *Store) RecentFailuresBetween(ctx context.Context, fromMs, toMs int64, limit int) ([]RecentFailure, error) {
	return s.UsageEvents.RecentFailuresBetween(ctx, fromMs, toMs, limit)
}

func (s *Store) HourlyTimelineBetween(ctx context.Context, fromMs, toMs int64) ([]TimelinePoint, error) {
	return s.UsageEvents.HourlyTimelineBetween(ctx, fromMs, toMs)
}

func (s *Store) BucketTimelineBetween(ctx context.Context, fromMs, toMs int64, bucketMs int64) ([]TimelinePoint, error) {
	return s.UsageEvents.BucketTimelineBetween(ctx, fromMs, toMs, bucketMs)
}

func (s *Store) AggregateWithFilter(ctx context.Context, filter AnalyticsFilter) (Aggregate, error) {
	return s.UsageEvents.AggregateWithFilter(ctx, filter)
}

func (s *Store) ModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter, limit int) ([]ModelStat, error) {
	return s.UsageEvents.ModelStatsWithFilter(ctx, filter, limit)
}

func (s *Store) ModelStatsForPricingWithFilter(ctx context.Context, filter AnalyticsFilter) ([]ModelStat, error) {
	return s.UsageEvents.ModelStatsForPricingWithFilter(ctx, filter)
}

func (s *Store) TimelineWithFilter(ctx context.Context, filter AnalyticsFilter, granularity string, location *time.Location) ([]TimelinePoint, error) {
	return s.UsageEvents.TimelineWithFilter(ctx, filter, granularity, location)
}

func (s *Store) LatencyPercentilesWithFilter(ctx context.Context, filter AnalyticsFilter, granularity string, location *time.Location) ([]LatencyPercentiles, error) {
	return s.UsageEvents.LatencyPercentilesWithFilter(ctx, filter, granularity, location)
}

func (s *Store) LatencySummaryWithFilter(ctx context.Context, filter AnalyticsFilter) (LatencySummary, error) {
	return s.UsageEvents.LatencySummaryWithFilter(ctx, filter)
}

func (s *Store) HourlyDistributionWithFilter(ctx context.Context, filter AnalyticsFilter, location *time.Location) ([]HourlyPoint, error) {
	return s.UsageEvents.HourlyDistributionWithFilter(ctx, filter, location)
}

func (s *Store) FilterOptionValuesWithFilter(ctx context.Context, filter AnalyticsFilter) (FilterOptionValues, error) {
	return s.UsageEvents.FilterOptionValuesWithFilter(ctx, filter)
}

func (s *Store) FilterSelectorValuesWithFilter(ctx context.Context, filter AnalyticsFilter) (FilterSelectorValues, error) {
	return s.UsageEvents.FilterSelectorValuesWithFilter(ctx, filter)
}

func (s *Store) HeatmapWithFilter(ctx context.Context, filter AnalyticsFilter, location *time.Location) ([]HeatmapPoint, error) {
	return s.UsageEvents.HeatmapWithFilter(ctx, filter, location)
}

func (s *Store) ChannelModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]ChannelModelStat, error) {
	return s.UsageEvents.ChannelModelStatsWithFilter(ctx, filter)
}

func (s *Store) ChannelProviderModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]ChannelProviderModelStat, error) {
	return s.UsageEvents.ChannelProviderModelStatsWithFilter(ctx, filter)
}

func (s *Store) FailureSourcesWithFilter(ctx context.Context, filter AnalyticsFilter) ([]FailureSourceStat, error) {
	return s.UsageEvents.FailureSourcesWithFilter(ctx, filter)
}

func (s *Store) AccountModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]AccountModelStat, error) {
	return s.UsageEvents.AccountModelStatsWithFilter(ctx, filter)
}

func (s *Store) AccountModelStatsForPricingWithFilter(ctx context.Context, filter AnalyticsFilter) ([]AccountModelStat, error) {
	return s.UsageEvents.AccountModelStatsForPricingWithFilter(ctx, filter)
}

func (s *Store) AccountWindowModelStats(ctx context.Context, windows []AccountWindowUsageQuery) ([]AccountWindowModelStat, error) {
	return s.UsageEvents.AccountWindowModelStats(ctx, windows)
}

func (s *Store) CredentialModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]CredentialModelStat, error) {
	return s.UsageEvents.CredentialModelStatsWithFilter(ctx, filter)
}

func (s *Store) CredentialTimelineWithFilter(ctx context.Context, filter AnalyticsFilter, granularity string, location *time.Location) ([]CredentialTimelinePoint, error) {
	return s.UsageEvents.CredentialTimelineWithFilter(ctx, filter, granularity, location)
}

func (s *Store) APIKeyTimelineWithFilter(ctx context.Context, filter AnalyticsFilter, granularity string, location *time.Location) ([]APIKeyTimelinePoint, error) {
	return s.UsageEvents.APIKeyTimelineWithFilter(ctx, filter, granularity, location)
}

func (s *Store) APIKeyModelStatsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]APIKeyModelStat, error) {
	return s.UsageEvents.APIKeyModelStatsWithFilter(ctx, filter)
}

func (s *Store) APIKeyModelStatsForPricingWithFilter(ctx context.Context, filter AnalyticsFilter) ([]APIKeyModelStat, error) {
	return s.UsageEvents.APIKeyModelStatsForPricingWithFilter(ctx, filter)
}

func (s *Store) TaskBucketsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]TaskBucket, error) {
	return s.UsageEvents.TaskBucketsWithFilter(ctx, filter)
}

func (s *Store) SummarizeTaskBucketsWithFilter(ctx context.Context, filter AnalyticsFilter) (TaskBucketSummary, error) {
	return s.UsageEvents.SummarizeTaskBucketsWithFilter(ctx, filter)
}

func (s *Store) RecentFailuresWithFilter(ctx context.Context, filter AnalyticsFilter, limit int) ([]RecentFailure, error) {
	return s.UsageEvents.RecentFailuresWithFilter(ctx, filter, limit)
}

func (s *Store) EventsPageWithFilter(ctx context.Context, filter AnalyticsFilter, beforeMS int64, beforeID int64, limit int) (EventsPage, error) {
	return s.UsageEvents.EventsPageWithFilter(ctx, filter, beforeMS, beforeID, limit)
}

func (s *Store) EventsCountWithFilter(ctx context.Context, filter AnalyticsFilter) (int64, error) {
	return s.UsageEvents.EventsCountWithFilter(ctx, filter)
}

func (s *Store) LatestHeaderSnapshots(ctx context.Context, sinceMS int64, limit int) ([]HeaderSnapshot, error) {
	return s.UsageEvents.LatestHeaderSnapshots(ctx, sinceMS, limit)
}

func (s *Store) ActiveDaysWithFilter(ctx context.Context, filter AnalyticsFilter, location *time.Location) (int64, error) {
	return s.UsageEvents.ActiveDaysWithFilter(ctx, filter, location)
}

func (s *Store) ZeroTokenModelsWithFilter(ctx context.Context, filter AnalyticsFilter) ([]string, error) {
	return s.UsageEvents.ZeroTokenModelsWithFilter(ctx, filter)
}
