package usagepricing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

// These are work limits for an optional optimization, not latency SLAs.
// Intact history can always take the existing revision-mismatch rebuild path.
const (
	stateAHistoryRowBudget  = 1024
	stateARestampRowBudget  = 4096
	stateATargetBytesBudget = 64 * 1024
)

type historicalUsageEvidence uint8

const (
	historicalUsageUnknown historicalUsageEvidence = iota
	historicalUsagePresent
	historicalUsageAbsent
)

// Check at most budget+1 rows in primary-key order. The LIMIT bounds the
// input, not the number of matching rows. Keep SQL's existing three-arm
// identity semantics, including NULL/empty-string fallbacks.
func boundedHistoricalUsageTx(ctx context.Context, tx *sql.Tx, encodedTargets string, budget int) (historicalUsageEvidence, error) {
	if budget <= 0 || len(encodedTargets) > stateATargetBytesBudget {
		return historicalUsageUnknown, ctx.Err()
	}
	requested := usageidentity.SQLEffectiveRequestedModelExpression("e.model", "e.requested_model")
	analytics := usageidentity.SQLRequestAnalyticsModelExpression("e.model", "e.requested_model")
	billing := fmt.Sprintf("coalesce(nullif(e.resolved_model, ''), %s)", analytics)
	query := fmt.Sprintf(`select (
		%s in (select value from json_each(?))
		or %s in (select value from json_each(?))
		or %s in (select value from json_each(?))
	) from usage_events e not indexed order by e.id limit ?`, billing, analytics, requested)
	rows, err := tx.QueryContext(ctx, query, encodedTargets, encodedTargets, encodedTargets, budget+1)
	if err != nil {
		return historicalUsageUnknown, err
	}
	defer rows.Close()

	seen := 0
	for rows.Next() {
		if seen == budget {
			if err := rows.Close(); err != nil {
				return historicalUsageUnknown, err
			}
			return historicalUsageUnknown, ctx.Err()
		}
		var found bool
		if err := rows.Scan(&found); err != nil {
			return historicalUsageUnknown, err
		}
		seen++
		if found {
			if err := rows.Close(); err != nil {
				return historicalUsageUnknown, err
			}
			return historicalUsagePresent, ctx.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return historicalUsageUnknown, err
	}
	if err := ctx.Err(); err != nil {
		return historicalUsageUnknown, err
	}
	return historicalUsageAbsent, nil
}

type stateARestampTable struct {
	name  string
	index string
}

type stateARestampGroup struct {
	stateTable     string
	rollupName     string
	schema         int
	formatRevision func(string) string
	tables         []stateARestampTable
}

func (g stateARestampGroup) revisionFor(base string) string {
	if g.formatRevision != nil {
		return g.formatRevision(base)
	}
	return base
}

func stateARestampGroups() []stateARestampGroup {
	return []stateARestampGroup{
		{
			stateTable: "usage_pricing_rollup_state",
			rollupName: RollupName,
			schema:     SchemaVersion,
			tables: []stateARestampTable{
				{"usage_pricing_hourly_rollups_v1", "idx_usage_pricing_hourly_bucket"},
				{"usage_pricing_account_rollups_v1", "idx_usage_pricing_account_key"},
			},
		},
		{
			stateTable: "usage_monitoring_rollup_state",
			rollupName: statsRollupName,
			schema:     statsSchemaVersion,
			tables: []stateARestampTable{
				{"usage_monitoring_account_daily_rollups_v1", "idx_usage_monitoring_account_daily_bucket"},
				{"usage_monitoring_api_key_daily_rollups_v1", "idx_usage_monitoring_api_key_daily_bucket"},
			},
		},
		{
			stateTable:     "usage_analytics_cube_state",
			rollupName:     usageidentity.AnalyticsCubeRollupName,
			schema:         usageidentity.AnalyticsCubeSchemaVersion,
			formatRevision: usageidentity.AnalyticsCubeStructureRevision,
			tables: []stateARestampTable{
				{"usage_analytics_hourly_cube_v1", "idx_usage_analytics_cube_rev_bucket"},
			},
		},
	}
}

func advanceUnusedPriceStateABoundedTx(ctx context.Context, tx *sql.Tx, before, after, encodedTargets string, nowMS int64) error {
	evidence, err := boundedHistoricalUsageTx(ctx, tx, encodedTargets, stateAHistoryRowBudget)
	if err != nil {
		return err
	}
	if evidence != historicalUsageAbsent {
		return ctx.Err()
	}
	return boundedStateARestampTx(ctx, tx, before, after, nowMS, stateARestampRowBudget)
}

// Preflight ALL applicable tables against a single budget before mutating
// anything. Count both stale target rows and old revision rows. Explicit
// revision-leading indexes bound the preflight AND the subsequent mutations;
// missing/unsuitable indexes disable this optimization, never history guards.
func boundedStateARestampTx(ctx context.Context, tx *sql.Tx, before, after string, nowMS int64, budget int) error {
	if before == "" || after == "" || before == after || budget < 0 {
		return ctx.Err()
	}
	remaining := budget
	var applicable []stateARestampGroup
	for _, group := range stateARestampGroups() {
		groupBefore := group.revisionFor(before)
		groupAfter := group.revisionFor(after)
		var version int
		var status, revision string
		err := tx.QueryRowContext(ctx, "select schema_version, status, structure_revision from "+group.stateTable+" where rollup_name = ?", group.rollupName).Scan(&version, &status, &revision)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		// Same state guards as the retained-history restamp path.
		if version != group.schema || revision == "" || revision != groupBefore || status == "clearing" {
			continue
		}
		for i, table := range group.tables {
			var exists bool
			if err := tx.QueryRowContext(ctx, "select exists (select 1 from sqlite_master where type = 'table' and name = ?)", table.name).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("missing rollup table %s", table.name)
			}
			// Secondary indexes may be deferred until post-listen preparation
			// or offline cleanup. The migrated tables already have a
			// revision-leading composite primary-key index. Verify either
			// before using it; never require a deferred index to restamp.
			var index string
			err := tx.QueryRowContext(ctx, `select l.name
				from pragma_index_list(?) l
				join pragma_index_xinfo(l.name) i
				where (l.name = ? or l.origin = 'pk') and l.partial = 0
					and i.seqno = 0 and i.key = 1
					and i.name = 'structure_revision' and i.coll = 'BINARY'
				order by case when l.name = ? then 0 else 1 end, l.name
				limit 1`, table.name, table.index, table.index).Scan(&index)
			if errors.Is(err, sql.ErrNoRows) {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			// Quote the identifier obtained from SQLite metadata, and retain
			// the exact selected index for the mutation phase.
			table.index = "\"" + strings.ReplaceAll(index, "\"", "\"\"") + "\""
			group.tables[i] = table
			for _, rev := range []string{groupBefore, groupAfter} {
				var count int
				query := "select count(*) from (select 1 from " + table.name + " indexed by " + table.index + " where structure_revision = ? limit ?)"
				if err := tx.QueryRowContext(ctx, query, rev, remaining+1).Scan(&count); err != nil {
					return err
				}
				if count > remaining {
					return ctx.Err()
				}
				remaining -= count
			}
		}
		applicable = append(applicable, group)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, group := range applicable {
		groupBefore := group.revisionFor(before)
		groupAfter := group.revisionFor(after)
		for _, table := range group.tables {
			target := table.name + " indexed by " + table.index
			if _, err := tx.ExecContext(ctx, "delete from "+target+" where structure_revision = ?", groupAfter); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "update "+target+" set structure_revision = ? where structure_revision = ?", groupAfter, groupBefore); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "update "+group.stateTable+" set structure_revision = ?, updated_at_ms = ? where rollup_name = ? and structure_revision = ?", groupAfter, nowMS, group.rollupName, groupBefore); err != nil {
			return err
		}
	}
	return ctx.Err()
}
