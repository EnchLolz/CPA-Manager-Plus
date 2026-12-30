package modelprice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
)

var ErrStructureChangeAfterRawDeletion = errors.New("model price structure cannot change after archived raw usage has been deleted")
var ErrAssociationConflict = errors.New("model price changed concurrently; refresh and retry")

type Repository interface {
	LoadAll(ctx context.Context) (map[string]model.ModelPrice, error)
	LoadAllTx(ctx context.Context, tx *sql.Tx) (map[string]model.ModelPrice, error)
	ReplaceAll(ctx context.Context, prices map[string]model.ModelPrice) error
	ReplaceAllWithRevision(ctx context.Context, prices map[string]model.ModelPrice, expectedRevision string) error
	UpdateAssociation(ctx context.Context, modelID string, price model.ModelPrice, expected *model.ModelPrice) error
	UpsertSynced(ctx context.Context, prices map[string]model.ModelPrice) (model.ModelPriceSyncResult, error)
	UpsertSyncedWithWitness(ctx context.Context, prices map[string]model.ModelPrice, expectedBefore map[string]model.ModelPrice) (model.ModelPriceSyncResult, error)
}

type repository struct {
	db *sql.DB
}

type configuredFlag bool

func (f *configuredFlag) Scan(value any) error {
	switch value := value.(type) {
	case int64:
		*f = value != 0
		return nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("invalid configured flag numeric value %v", value)
		}
		*f = value != 0
		return nil
	default:
		return fmt.Errorf("invalid configured flag storage type %T", value)
	}
}

func New(db *sql.DB) Repository {
	return &repository{db: db}
}

func (r *repository) LoadAll(ctx context.Context) (map[string]model.ModelPrice, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	prices, err := r.LoadAllTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return prices, nil
}

func hasModelPricesColumnTx(ctx context.Context, tx *sql.Tx, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `pragma table_info(model_prices)`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (r *repository) LoadAllTx(ctx context.Context, tx *sql.Tx) (map[string]model.ModelPrice, error) {
	hasAssociationMode, err := hasModelPricesColumnTx(ctx, tx, "association_mode")
	if err != nil {
		return nil, err
	}
	associationExpr := `'' as association_mode`
	if hasAssociationMode {
		associationExpr = `association_mode`
	}
	rows, err := tx.QueryContext(ctx, `select
		model, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_read_configured, cache_creation_configured, source, source_model_id, `+associationExpr+`, raw_json,
		updated_at_ms, synced_at_ms
		from model_prices order by model`)
	if err != nil {
		return nil, err
	}

	prices := map[string]model.ModelPrice{}
	for rows.Next() {
		var modelID string
		var price model.ModelPrice
		var source, sourceModelID, associationMode, rawJSON sql.NullString
		var syncedAt sql.NullInt64
		var promptConfigured, completionConfigured, cacheReadConfigured, cacheCreationConfigured configuredFlag
		if err := rows.Scan(
			&modelID,
			&price.Prompt,
			&price.Completion,
			&price.Cache,
			&price.CacheRead,
			&price.CacheCreation,
			&promptConfigured,
			&completionConfigured,
			&cacheReadConfigured,
			&cacheCreationConfigured,
			&source,
			&sourceModelID,
			&associationMode,
			&rawJSON,
			&price.UpdatedAtMS,
			&syncedAt,
		); err != nil {
			return nil, err
		}
		price.Source = model.CanonicalizeModelPriceSource(source.String)
		price.PromptConfigured = bool(promptConfigured)
		price.CompletionConfigured = bool(completionConfigured)
		price.CacheReadConfigured = bool(cacheReadConfigured)
		price.CacheCreationConfigured = bool(cacheCreationConfigured)
		price.SourceModelID = strings.TrimSpace(sourceModelID.String)
		price.AssociationMode = model.NormalizeModelPriceAssociationMode(price.Source, price.SourceModelID, associationMode.String)
		price.RawJSON = rawJSON.String
		if syncedAt.Valid {
			value := syncedAt.Int64
			price.SyncedAtMS = &value
		}
		prices[modelID] = price
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	tierRows, err := tx.QueryContext(ctx, `select
		model, threshold_tokens, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_configured, cache_read_configured, cache_creation_configured
		from model_price_context_tiers order by model, threshold_tokens`)
	if err != nil {
		return nil, err
	}
	for tierRows.Next() {
		var modelID string
		var tier model.ModelPriceContextTier
		var promptConfigured, completionConfigured, cacheConfigured, cacheReadConfigured, cacheCreationConfigured configuredFlag
		if err := tierRows.Scan(
			&modelID,
			&tier.ThresholdTokens,
			&tier.Prompt,
			&tier.Completion,
			&tier.Cache,
			&tier.CacheRead,
			&tier.CacheCreation,
			&promptConfigured,
			&completionConfigured,
			&cacheConfigured,
			&cacheReadConfigured,
			&cacheCreationConfigured,
		); err != nil {
			return nil, err
		}
		tier.PromptConfigured = bool(promptConfigured)
		tier.CompletionConfigured = bool(completionConfigured)
		tier.CacheConfigured = bool(cacheConfigured)
		tier.CacheReadConfigured = bool(cacheReadConfigured)
		tier.CacheCreationConfigured = bool(cacheCreationConfigured)
		price, ok := prices[modelID]
		if !ok {
			continue
		}
		price.ContextTiers = append(price.ContextTiers, tier)
		prices[modelID] = price
	}
	if err := tierRows.Err(); err != nil {
		_ = tierRows.Close()
		return nil, err
	}
	if err := tierRows.Close(); err != nil {
		return nil, err
	}

	serviceTierRows, err := tx.QueryContext(ctx, `select
		model, mode, service_tier, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_configured, cache_read_configured, cache_creation_configured
		from model_price_service_tiers order by model, mode, service_tier`)
	if err != nil {
		return nil, err
	}
	for serviceTierRows.Next() {
		var modelID string
		var tier model.ModelPriceServiceTier
		var promptConfigured, completionConfigured, cacheConfigured, cacheReadConfigured, cacheCreationConfigured configuredFlag
		if err := serviceTierRows.Scan(
			&modelID,
			&tier.Mode,
			&tier.ServiceTier,
			&tier.Prompt,
			&tier.Completion,
			&tier.Cache,
			&tier.CacheRead,
			&tier.CacheCreation,
			&promptConfigured,
			&completionConfigured,
			&cacheConfigured,
			&cacheReadConfigured,
			&cacheCreationConfigured,
		); err != nil {
			return nil, err
		}
		tier.PromptConfigured = bool(promptConfigured)
		tier.CompletionConfigured = bool(completionConfigured)
		tier.CacheConfigured = bool(cacheConfigured)
		tier.CacheReadConfigured = bool(cacheReadConfigured)
		tier.CacheCreationConfigured = bool(cacheCreationConfigured)
		price, ok := prices[modelID]
		if !ok {
			continue
		}
		price.ServiceTiers = append(price.ServiceTiers, tier)
		prices[modelID] = price
	}
	if err := serviceTierRows.Err(); err != nil {
		_ = serviceTierRows.Close()
		return nil, err
	}
	if err := serviceTierRows.Close(); err != nil {
		return nil, err
	}
	return prices, nil
}

func (r *repository) ReplaceAll(ctx context.Context, prices map[string]model.ModelPrice) error {
	return r.ReplaceAllWithRevision(ctx, prices, "")
}

func (r *repository) ReplaceAllWithRevision(ctx context.Context, prices map[string]model.ModelPrice, expectedRevision string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	beforePrices, err := r.LoadAllTx(ctx, tx)
	if err != nil {
		return err
	}
	expectedRevision = strings.TrimSpace(expectedRevision)
	if expectedRevision != "" && model.ModelPriceTableRevision(beforePrices) != expectedRevision {
		return ErrAssociationConflict
	}

	normalizedPrices := make(map[string]model.ModelPrice, len(prices))
	for modelID, price := range prices {
		if err := model.ValidateModelPrice(modelID, price); err != nil {
			return err
		}
		price.ContextTiers, err = model.NormalizeModelPriceContextTiers(price.ContextTiers)
		if err != nil {
			return err
		}
		price.ServiceTiers, err = model.NormalizeModelPriceServiceTiers(price.ServiceTiers)
		if err != nil {
			return err
		}
		price.Source = model.CanonicalizeModelPriceSource(price.Source)
		price.SourceModelID = strings.TrimSpace(price.SourceModelID)
		if strings.TrimSpace(price.AssociationMode) == "" {
			if before, existed := beforePrices[modelID]; existed {
				sameIdentity := strings.EqualFold(before.Source, price.Source) && before.SourceModelID == price.SourceModelID
				if sameIdentity && (before.AssociationMode == model.ModelPriceAssociationPinned || before.AssociationMode == model.ModelPriceAssociationManual) {
					price.AssociationMode = before.AssociationMode
				} else if expectedRevision == "" && before.AssociationMode == model.ModelPriceAssociationPinned && !sameIdentity {
					// Reject ambiguous legacy unversioned PUT that omits associationMode while replacing a pinned row with a different source identity.
					return ErrAssociationConflict
				}
			}
		}
		price.AssociationMode = model.NormalizeModelPriceAssociationMode(price.Source, price.SourceModelID, price.AssociationMode)
		normalizedPrices[modelID] = price
	}

	now := time.Now().UnixMilli()
	beforeRevision := model.ModelPriceStructureRevision(beforePrices)
	afterRevision := model.ModelPriceStructureRevision(normalizedPrices)
	changedKeys := model.StructurallyChangedModelPriceKeys(beforePrices, normalizedPrices)
	if len(changedKeys) > 0 || beforeRevision != afterRevision {
		if err := usagepricing.CheckAndAdvanceUnusedPriceStructureChangeTx(
			ctx,
			tx,
			beforeRevision,
			afterRevision,
			changedKeys,
			now,
		); err != nil {
			if errors.Is(err, usagepricing.ErrRetainedPricingHistoryIncomplete) {
				return fmt.Errorf("%w: %v", ErrStructureChangeAfterRawDeletion, err)
			}
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `delete from model_price_service_tiers`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `delete from model_price_context_tiers`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `delete from model_prices`); err != nil {
		return err
	}
	if len(normalizedPrices) == 0 {
		return tx.Commit()
	}

	stmt, err := tx.PrepareContext(ctx, `insert into model_prices (
		model, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_read_configured, cache_creation_configured, source, source_model_id,
		association_mode, raw_json, updated_at_ms, synced_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	tierStmt, err := prepareContextTierInsert(ctx, tx)
	if err != nil {
		return err
	}
	defer tierStmt.Close()
	serviceTierStmt, err := prepareServiceTierInsert(ctx, tx)
	if err != nil {
		return err
	}
	defer serviceTierStmt.Close()

	for modelID, price := range normalizedPrices {
		rowUpdatedAt := now
		if before, existed := beforePrices[modelID]; existed && rowUpdatedAt <= before.UpdatedAtMS {
			rowUpdatedAt = before.UpdatedAtMS + 1
		}
		syncedAt := price.SyncedAtMS
		if syncedAt == nil && price.AssociationMode == model.ModelPriceAssociationPinned {
			ts := rowUpdatedAt
			syncedAt = &ts
		}
		if _, err := stmt.ExecContext(
			ctx,
			modelID,
			price.Prompt,
			price.Completion,
			price.Cache,
			price.CacheRead,
			price.CacheCreation,
			price.PromptConfigured,
			price.CompletionConfigured,
			price.CacheReadConfigured,
			price.CacheCreationConfigured,
			nullString(price.Source),
			nullString(price.SourceModelID),
			price.AssociationMode,
			nullString(price.RawJSON),
			rowUpdatedAt,
			nullInt(syncedAt),
		); err != nil {
			return err
		}
		if err := insertContextTiers(ctx, tierStmt, modelID, price.ContextTiers); err != nil {
			return err
		}
		if err := insertServiceTiers(ctx, serviceTierStmt, modelID, price.ServiceTiers); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *repository) UpdateAssociation(ctx context.Context, modelID string, price model.ModelPrice, expected *model.ModelPrice) error {
	modelID = strings.TrimSpace(modelID)
	if err := model.ValidateModelPrice(modelID, price); err != nil {
		return err
	}
	if expected == nil {
		return errors.New("expected row snapshot is required")
	}
	var err error
	price.ContextTiers, err = model.NormalizeModelPriceContextTiers(price.ContextTiers)
	if err != nil {
		return err
	}
	price.ServiceTiers, err = model.NormalizeModelPriceServiceTiers(price.ServiceTiers)
	if err != nil {
		return err
	}
	price.Source = model.CanonicalizeModelPriceSource(price.Source)
	price.SourceModelID = strings.TrimSpace(price.SourceModelID)
	price.AssociationMode = model.NormalizeModelPriceAssociationMode(price.Source, price.SourceModelID, price.AssociationMode)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	beforePrices, err := r.LoadAllTx(ctx, tx)
	if err != nil {
		return err
	}
	current, exists := beforePrices[modelID]
	if !exists || model.ModelPriceRowWitness(current) != model.ModelPriceRowWitness(*expected) {
		return ErrAssociationConflict
	}

	now := time.Now().UnixMilli()
	if now <= current.UpdatedAtMS {
		now = current.UpdatedAtMS + 1
	}
	syncedAt := price.SyncedAtMS
	if syncedAt == nil && price.AssociationMode == model.ModelPriceAssociationPinned {
		ts := now
		syncedAt = &ts
	}
	price.UpdatedAtMS = now
	price.SyncedAtMS = syncedAt

	afterPrices := make(map[string]model.ModelPrice, len(beforePrices))
	for k, v := range beforePrices {
		afterPrices[k] = v
	}
	afterPrices[modelID] = price

	beforeRevision := model.ModelPriceStructureRevision(beforePrices)
	afterRevision := model.ModelPriceStructureRevision(afterPrices)
	changedKeys := model.StructurallyChangedModelPriceKeys(beforePrices, afterPrices)
	if len(changedKeys) > 0 || beforeRevision != afterRevision {
		if err := usagepricing.CheckAndAdvanceUnusedPriceStructureChangeTx(
			ctx,
			tx,
			beforeRevision,
			afterRevision,
			changedKeys,
			now,
		); err != nil {
			if errors.Is(err, usagepricing.ErrRetainedPricingHistoryIncomplete) {
				return fmt.Errorf("%w: %v", ErrStructureChangeAfterRawDeletion, err)
			}
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `update model_prices set
		prompt_per_1m = ?,
		completion_per_1m = ?,
		cache_per_1m = ?,
		cache_read_per_1m = ?,
		cache_creation_per_1m = ?,
		prompt_configured = ?,
		completion_configured = ?,
		cache_read_configured = ?,
		cache_creation_configured = ?,
		source = ?,
		source_model_id = ?,
		association_mode = ?,
		raw_json = ?,
		updated_at_ms = ?,
		synced_at_ms = ?
		where model = ?`,
		price.Prompt,
		price.Completion,
		price.Cache,
		price.CacheRead,
		price.CacheCreation,
		price.PromptConfigured,
		price.CompletionConfigured,
		price.CacheReadConfigured,
		price.CacheCreationConfigured,
		nullString(price.Source),
		nullString(price.SourceModelID),
		price.AssociationMode,
		nullString(price.RawJSON),
		now,
		nullInt(syncedAt),
		modelID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `delete from model_price_context_tiers where model = ?`, modelID); err != nil {
		return err
	}
	tierStmt, err := prepareContextTierInsert(ctx, tx)
	if err != nil {
		return err
	}
	defer tierStmt.Close()
	if err := insertContextTiers(ctx, tierStmt, modelID, price.ContextTiers); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `delete from model_price_service_tiers where model = ?`, modelID); err != nil {
		return err
	}
	serviceTierStmt, err := prepareServiceTierInsert(ctx, tx)
	if err != nil {
		return err
	}
	defer serviceTierStmt.Close()
	if err := insertServiceTiers(ctx, serviceTierStmt, modelID, price.ServiceTiers); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *repository) UpsertSynced(ctx context.Context, prices map[string]model.ModelPrice) (model.ModelPriceSyncResult, error) {
	return r.upsertSynced(ctx, prices, nil)
}

func (r *repository) UpsertSyncedWithWitness(ctx context.Context, prices map[string]model.ModelPrice, expectedBefore map[string]model.ModelPrice) (model.ModelPriceSyncResult, error) {
	return r.upsertSynced(ctx, prices, expectedBefore)
}

func (r *repository) upsertSynced(ctx context.Context, prices map[string]model.ModelPrice, expectedBefore map[string]model.ModelPrice) (model.ModelPriceSyncResult, error) {
	if len(prices) == 0 {
		return model.ModelPriceSyncResult{}, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	beforePrices, err := r.LoadAllTx(ctx, tx)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}

	stmt, err := tx.PrepareContext(ctx, `insert into model_prices (
		model, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_read_configured, cache_creation_configured, source, source_model_id,
		association_mode, raw_json, updated_at_ms, synced_at_ms
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	on conflict(model) do update set
		prompt_per_1m = excluded.prompt_per_1m,
		completion_per_1m = excluded.completion_per_1m,
		cache_per_1m = excluded.cache_per_1m,
		cache_read_per_1m = excluded.cache_read_per_1m,
		cache_creation_per_1m = excluded.cache_creation_per_1m,
		prompt_configured = excluded.prompt_configured,
		completion_configured = excluded.completion_configured,
		cache_read_configured = excluded.cache_read_configured,
		cache_creation_configured = excluded.cache_creation_configured,
		source = excluded.source,
		source_model_id = excluded.source_model_id,
		association_mode = excluded.association_mode,
		raw_json = excluded.raw_json,
		updated_at_ms = excluded.updated_at_ms,
		synced_at_ms = excluded.synced_at_ms`)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer stmt.Close()
	deleteTierStmt, err := tx.PrepareContext(ctx, `delete from model_price_context_tiers where model = ?`)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer deleteTierStmt.Close()
	tierStmt, err := prepareContextTierInsert(ctx, tx)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer tierStmt.Close()
	deleteServiceTierStmt, err := tx.PrepareContext(ctx, `delete from model_price_service_tiers where model = ?`)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer deleteServiceTierStmt.Close()
	serviceTierStmt, err := prepareServiceTierInsert(ctx, tx)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	defer serviceTierStmt.Close()

	now := time.Now().UnixMilli()
	result := model.ModelPriceSyncResult{}
	for modelID, price := range prices {
		if err := model.ValidateModelPrice(modelID, price); err != nil {
			result.Skipped++
			continue
		}
		price.ContextTiers, err = model.NormalizeModelPriceContextTiers(price.ContextTiers)
		if err != nil {
			result.Skipped++
			continue
		}
		price.ServiceTiers, err = model.NormalizeModelPriceServiceTiers(price.ServiceTiers)
		if err != nil {
			result.Skipped++
			continue
		}
		price.Source = model.CanonicalizeModelPriceSource(price.Source)
		price.SourceModelID = strings.TrimSpace(price.SourceModelID)
		if price.Source == "" {
			price.Source = "sync"
		}
		if price.SourceModelID == "" {
			price.SourceModelID = modelID
		}
		price.AssociationMode = model.NormalizeModelPriceAssociationMode(price.Source, price.SourceModelID, price.AssociationMode)
		before, existsNow := beforePrices[modelID]
		if expectedBefore != nil {
			expected, hadExpected := expectedBefore[modelID]
			if hadExpected != existsNow || (hadExpected && model.ModelPriceRowWitness(before) != model.ModelPriceRowWitness(expected)) {
				result.Preserved = append(result.Preserved, modelID)
				continue
			}
		}
		oldPinned := existsNow && before.AssociationMode == model.ModelPriceAssociationPinned
		newPinned := price.AssociationMode == model.ModelPriceAssociationPinned
		if (existsNow && before.AssociationMode == model.ModelPriceAssociationManual) || oldPinned != newPinned ||
			(oldPinned && (!strings.EqualFold(before.Source, price.Source) || before.SourceModelID != price.SourceModelID)) {
			result.Preserved = append(result.Preserved, modelID)
			continue
		}
		rowUpdatedAt := now
		if existsNow && rowUpdatedAt <= before.UpdatedAtMS {
			rowUpdatedAt = before.UpdatedAtMS + 1
		}
		price.UpdatedAtMS = rowUpdatedAt
		price.SyncedAtMS = &rowUpdatedAt
		_, err = stmt.ExecContext(
			ctx,
			modelID,
			price.Prompt,
			price.Completion,
			price.Cache,
			price.CacheRead,
			price.CacheCreation,
			price.PromptConfigured,
			price.CompletionConfigured,
			price.CacheReadConfigured,
			price.CacheCreationConfigured,
			nullString(price.Source),
			nullString(price.SourceModelID),
			price.AssociationMode,
			nullString(price.RawJSON),
			rowUpdatedAt,
			rowUpdatedAt,
		)
		if err != nil {
			return model.ModelPriceSyncResult{}, err
		}
		if _, err := deleteTierStmt.ExecContext(ctx, modelID); err != nil {
			return model.ModelPriceSyncResult{}, err
		}
		if err := insertContextTiers(ctx, tierStmt, modelID, price.ContextTiers); err != nil {
			return model.ModelPriceSyncResult{}, err
		}
		if _, err := deleteServiceTierStmt.ExecContext(ctx, modelID); err != nil {
			return model.ModelPriceSyncResult{}, err
		}
		if err := insertServiceTiers(ctx, serviceTierStmt, modelID, price.ServiceTiers); err != nil {
			return model.ModelPriceSyncResult{}, err
		}
		result.Imported++
	}
	afterPrices, err := r.LoadAllTx(ctx, tx)
	if err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	beforeRevision := model.ModelPriceStructureRevision(beforePrices)
	afterRevision := model.ModelPriceStructureRevision(afterPrices)
	changedKeys := model.StructurallyChangedModelPriceKeys(beforePrices, afterPrices)
	if len(changedKeys) > 0 || beforeRevision != afterRevision {
		if err := usagepricing.CheckAndAdvanceUnusedPriceStructureChangeTx(
			ctx,
			tx,
			beforeRevision,
			afterRevision,
			changedKeys,
			now,
		); err != nil {
			if errors.Is(err, usagepricing.ErrRetainedPricingHistoryIncomplete) {
				return model.ModelPriceSyncResult{}, fmt.Errorf("%w: %v", ErrStructureChangeAfterRawDeletion, err)
			}
			return model.ModelPriceSyncResult{}, err
		}
	}
	sort.Strings(result.Preserved)
	if err := tx.Commit(); err != nil {
		return model.ModelPriceSyncResult{}, err
	}
	return result, nil
}

func prepareContextTierInsert(ctx context.Context, tx *sql.Tx) (*sql.Stmt, error) {
	return tx.PrepareContext(ctx, `insert into model_price_context_tiers (
		model, threshold_tokens, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_configured, cache_read_configured, cache_creation_configured
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
}

func insertContextTiers(ctx context.Context, stmt *sql.Stmt, modelID string, tiers []model.ModelPriceContextTier) error {
	for _, tier := range tiers {
		if _, err := stmt.ExecContext(
			ctx,
			modelID,
			tier.ThresholdTokens,
			tier.Prompt,
			tier.Completion,
			tier.Cache,
			tier.CacheRead,
			tier.CacheCreation,
			tier.PromptConfigured,
			tier.CompletionConfigured,
			tier.CacheConfigured,
			tier.CacheReadConfigured,
			tier.CacheCreationConfigured,
		); err != nil {
			return err
		}
	}
	return nil
}

func prepareServiceTierInsert(ctx context.Context, tx *sql.Tx) (*sql.Stmt, error) {
	return tx.PrepareContext(ctx, `insert into model_price_service_tiers (
		model, mode, service_tier, prompt_per_1m, completion_per_1m, cache_per_1m, cache_read_per_1m, cache_creation_per_1m,
		prompt_configured, completion_configured, cache_configured, cache_read_configured, cache_creation_configured
	) values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
}

func insertServiceTiers(ctx context.Context, stmt *sql.Stmt, modelID string, tiers []model.ModelPriceServiceTier) error {
	for _, tier := range tiers {
		if _, err := stmt.ExecContext(
			ctx,
			modelID,
			tier.Mode,
			tier.ServiceTier,
			tier.Prompt,
			tier.Completion,
			tier.Cache,
			tier.CacheRead,
			tier.CacheCreation,
			tier.PromptConfigured,
			tier.CompletionConfigured,
			tier.CacheConfigured,
			tier.CacheReadConfigured,
			tier.CacheCreationConfigured,
		); err != nil {
			return err
		}
	}
	return nil
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}
