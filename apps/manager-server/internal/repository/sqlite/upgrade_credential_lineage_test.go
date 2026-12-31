package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestUpgradeCredentialLineageRuntimeRebindAuditMigration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		open    func(string) (*sql.DB, error)
		migrate func(*sql.DB) error
	}{
		{"full", Open, Migrate},
		{"operations_only", OpenUpgradeOperations, MigrateUpgradeOperations},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := tc.open(filepath.Join(t.TempDir(), "store.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			checkCompletedVersionsColumn := func() {
				t.Helper()
				var columnType, defaultValue string
				var notNull bool
				if err := db.QueryRow(`select type, "notnull", dflt_value
					from pragma_table_info('upgrade_credential_runtime_rebind_runs')
					where name = 'completed_lineage_versions_json'`).Scan(&columnType, &notNull, &defaultValue); err != nil || columnType != "TEXT" || !notNull || defaultValue != "''" {
					t.Fatalf("checkpoint column: type=%q notNull=%v default=%q, err=%v", columnType, notNull, defaultValue, err)
				}
			}
			checkCompletedVersionsColumn() // Fresh install.
			// Model an earlier draft of the item audit schema.
			if _, err := db.Exec(`alter table upgrade_credential_runtime_rebinds add column old_file_name text not null default '';
				alter table upgrade_credential_runtime_rebinds add column new_file_name text not null default '';
				alter table upgrade_credential_runtime_rebinds add column member_discriminator text not null default '';
				insert into upgrade_credential_runtime_rebinds (lineage_key, provenance_kind, target_table,
					old_auth_index, new_auth_index, provider, outcome, created_at_ms) values ('draft','upgrade_verified','quota_cooldowns','old','new','codex','rebound',50);
				drop table upgrade_credential_runtime_rebind_runs`); err != nil {
				t.Fatal(err)
			}
			if err := tc.migrate(db); err != nil {
				t.Fatal(err)
			}
			var columns, items int
			if err := db.QueryRow(`select count(*) from pragma_table_info('upgrade_credential_runtime_rebinds')
				where name in ('lineage_key', 'provenance_kind', 'target_table', 'provider', 'old_auth_index', 'new_auth_index',
					'destination_runtime_generation', 'upgrade_operation_id', 'upgrade_attempt', 'outcome', 'affected_rows', 'reason', 'created_at_ms')
				having count(*) = (select count(*) from pragma_table_info('upgrade_credential_runtime_rebinds'))`).Scan(&columns); err != nil || columns != 13 {
				t.Fatalf("opaque audit schema: %d columns, %v", columns, err)
			}
			if err := db.QueryRow(`select count(*) from upgrade_credential_runtime_rebinds`).Scan(&items); err != nil || items != 0 {
				t.Fatalf("draft audit retained: %d, %v", items, err)
			}
			// Model a pre-checkpoint run table with a completed run already recorded.
			if _, err := db.Exec(`alter table upgrade_credential_runtime_rebind_runs drop column completed_lineage_versions_json;
				insert into upgrade_credential_runtime_rebind_runs (upgrade_operation_id, status, rebound_count, updated_at_ms)
				values (17,'rebound',3,50)`); err != nil {
				t.Fatal(err)
			}
			for _, i := range []string{"idx_upgrade_cred_runtime_rebinds_lineage", "idx_upgrade_cred_runtime_rebinds_op"} {
				var table string
				if err := db.QueryRow(`select tbl_name from sqlite_master where type = 'index' and name = ?`, i).Scan(&table); err != nil || table != "upgrade_credential_runtime_rebinds" {
					t.Fatalf("index %s: got table %q and error %v", i, table, err)
				}
			}
			if _, err := db.Exec(`insert into upgrade_credential_runtime_rebinds (lineage_key, provenance_kind, target_table,
				old_auth_index, new_auth_index, provider, outcome, created_at_ms)
				values ('lineage','upgrade_verified','quota_cooldowns','a1','b2','codex','rebound',50)`); err != nil {
				t.Fatal(err)
			}
			var attempt, attemptType string
			if err := db.QueryRow(`select upgrade_attempt, typeof(upgrade_attempt) from upgrade_credential_runtime_rebinds`).Scan(&attempt, &attemptType); err != nil || attempt != "" || attemptType != "text" {
				t.Fatalf("audit attempt = %q (%q), %v; want empty text", attempt, attemptType, err)
			}
			if err := tc.migrate(db); err != nil {
				t.Fatal(err)
			}
			checkCompletedVersionsColumn()
			var status, versions string
			var rebound int
			var updated int64
			if err := db.QueryRow(`select status, rebound_count, updated_at_ms, completed_lineage_versions_json
				from upgrade_credential_runtime_rebind_runs where upgrade_operation_id = 17`).Scan(&status, &rebound, &updated, &versions); err != nil || status != "rebound" || rebound != 3 || updated != 50 || versions != "" {
				t.Fatalf("migrated run: status=%q rebound=%d updated=%d versions=%q, err=%v", status, rebound, updated, versions, err)
			}
			for _, table := range []string{"upgrade_credential_runtime_rebinds", "upgrade_credential_runtime_rebind_runs"} {
				var count int
				if err := db.QueryRow(`select count(*) from ` + table).Scan(&count); err != nil || count != 1 {
					t.Fatalf("idempotent migrate of %s: %d, %v", table, count, err)
				}
			}
		})
	}
}
