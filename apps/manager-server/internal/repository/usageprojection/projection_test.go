package usageprojection

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

func TestSearchIndexLikePatternKeepsExactFallbackBoundary(t *testing.T) {
	tests := []struct {
		name        string
		query       string
		wantPattern string
		wantOK      bool
	}{
		{name: "ordinary substring", query: " Trace-ABC ", wantPattern: "%trace-abc%", wantOK: true},
		{name: "three unicode characters", query: "中文测", wantPattern: "%中文测%", wantOK: true},
		{name: "one character", query: "a", wantOK: false},
		{name: "two characters", query: "ab", wantOK: false},
		{name: "two unicode characters", query: "中文", wantOK: false},
		{name: "percent wildcard", query: "trace%", wantOK: false},
		{name: "underscore wildcard", query: "trace_", wantOK: false},
		{name: "projection separator", query: "a\x1fb", wantOK: false},
		{name: "control character", query: "a\nb", wantOK: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pattern, ok := SearchIndexLikePattern(test.query)
			if ok != test.wantOK || pattern != test.wantPattern {
				t.Fatalf("SearchIndexLikePattern(%q) = %q, %v; want %q, %v", test.query, pattern, ok, test.wantPattern, test.wantOK)
			}
		})
	}
}

func TestVerifyRetainedEdgeTx(t *testing.T) {
	ctx := context.Background()
	setupDB := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		schema := `
			create table usage_monitoring_rollup_state (
				rollup_name text primary key,
				schema_version int,
				structure_revision text,
				status text,
				coverage_event_id int
			);
			create table usage_archive_event_refs (
				raw_event_id int,
				raw_deleted_at_ms int,
				timestamp_ms int
			);
			create table usage_monitoring_event_projection_v1 (
				event_id int
			);
		`
		if _, err := db.Exec(schema); err != nil {
			t.Fatalf("create schema: %v", err)
		}
		return db
	}

	currentRevision := usageidentity.MonitoringProjectionStructureRevision()

	t.Run("missing projection state", func(t *testing.T) {
		db := setupDB(t)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("incompatible schema version", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 0, ?, 'ready', 10)`, currentRevision); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("incompatible structure revision", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 1, 'obsolete', 'ready', 10)`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("clearing status", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 1, ?, 'clearing', 10)`, currentRevision); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("missing deleted edge event in projection", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 1, ?, 'ready', 10)`, currentRevision); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into usage_archive_event_refs values (5, 1500, 1500)`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("edge event beyond coverage ID", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 1, ?, 'ready', 5)`, currentRevision); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into usage_archive_event_refs values (10, 1500, 1500)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into usage_monitoring_event_projection_v1 values (10)`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if !errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("expected ErrRetainedCoverageIncomplete, got %v", err)
		}
	})

	t.Run("complete retained edge", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`insert into usage_monitoring_rollup_state values ('projection_v1', 1, ?, 'ready', 10)`, currentRevision); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into usage_archive_event_refs values (5, 1500, 1500)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`insert into usage_monitoring_event_projection_v1 values (5)`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("real SQL query error does not return ErrRetainedCoverageIncomplete", func(t *testing.T) {
		db := setupDB(t)
		if _, err := db.Exec(`drop table usage_monitoring_rollup_state`); err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = VerifyRetainedEdgeTx(ctx, tx, 1000, 2000)
		if err == nil {
			t.Fatal("expected error on dropped table, got nil")
		}
		if errors.Is(err, ErrRetainedCoverageIncomplete) {
			t.Fatalf("SQL query error must not be classified as ErrRetainedCoverageIncomplete: %v", err)
		}
	})
}

func TestUpsertEventsPopulatesResponseModelFailCodeAndClientCategory(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	schema := `
		create table usage_events (
			id integer primary key,
			request_id text,
			event_hash text,
			timestamp_ms integer,
			provider text,
			executor_type text,
			model text,
			requested_model text,
			resolved_model text,
			response_model text,
			endpoint text,
			method text,
			path text,
			client_ip text,
			x_forwarded_for text,
			user_agent text,
			client_category text,
			auth_index text,
			source text,
			source_hash text,
			api_key_hash text,
			account_snapshot text,
			auth_label_snapshot text,
			auth_file_snapshot text,
			auth_provider_snapshot text,
			auth_account_id_snapshot text,
			auth_project_id_snapshot text,
			reasoning_effort text,
			service_tier text,
			failed integer,
			fail_code text,
			fail_summary text,
			latency_ms integer,
			input_tokens integer,
			output_tokens integer,
			reasoning_tokens integer,
			cached_tokens integer,
			cache_tokens integer,
			cache_read_tokens integer,
			cache_creation_tokens integer,
			normalized_total_input_tokens integer,
			total_tokens integer,
			header_quota_plan_type text,
			header_error_kind text,
			header_error_code text,
			header_trace_id text
		);
		create table usage_monitoring_event_projection_v1 (
			event_id integer primary key,
			timestamp_ms integer not null,
			search_text text not null,
			account_key text not null,
			provider text not null,
			executor_type text not null,
			model text not null,
			requested_model text not null default '',
			analytics_model text not null,
			resolved_model text not null,
			response_model text not null default '',
			auth_index text not null,
			source text not null,
			source_hash text not null,
			api_key_hash text not null,
			account_snapshot text not null,
			auth_label_snapshot text not null,
			auth_file_snapshot text not null,
			auth_provider_snapshot text not null,
			auth_account_id_snapshot text not null default '',
			auth_project_id_snapshot text not null,
			reasoning_effort text not null,
			service_tier text not null,
			failed integer not null,
			fail_code text not null default '',
			client_category text not null default '',
			latency_ms integer,
			input_tokens integer not null,
			output_tokens integer not null,
			reasoning_tokens integer not null,
			cached_tokens integer not null,
			cache_tokens integer not null,
			cache_read_tokens integer not null,
			cache_creation_tokens integer not null,
			normalized_total_input_tokens integer not null,
			total_tokens integer not null,
			header_quota_plan_type text not null,
			header_error_kind text not null,
			header_error_code text not null,
			header_trace_id text not null,
			updated_at_ms integer not null
		);
		insert into usage_events (
			id, event_hash, timestamp_ms, model, response_model, failed, fail_code, client_category,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_tokens,
			cache_read_tokens, cache_creation_tokens, normalized_total_input_tokens, total_tokens
		) values (
			1, 'hash-1', 1000, 'gpt-4o', 'gpt-4o-2026-08', 1, 'rate_limit_exceeded', 'cursor',
			10, 5, 0, 0, 0, 0, 0, 10, 15
		);
	`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := UpsertEventIDs(ctx, tx, []int64{1}, 2000); err != nil {
		_ = tx.Rollback()
		t.Fatalf("UpsertEventIDs: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var respModel, failCode, clientCat string
	if err := db.QueryRowContext(ctx, `select response_model, fail_code, client_category from usage_monitoring_event_projection_v1 where event_id = 1`).Scan(&respModel, &failCode, &clientCat); err != nil {
		t.Fatalf("read projection row: %v", err)
	}
	if respModel != "gpt-4o-2026-08" || failCode != "rate_limit_exceeded" || clientCat != "cursor" {
		t.Fatalf("projection fields = (%q, %q, %q)", respModel, failCode, clientCat)
	}
}
