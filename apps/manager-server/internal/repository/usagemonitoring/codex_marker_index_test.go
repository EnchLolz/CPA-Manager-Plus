package usagemonitoring

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

// SQLite only uses the partial index while its where clause matches the query.
func TestCodexMarkerReadUsesPartialIndex(t *testing.T) {
	ctx := context.Background()
	db, err := sqliterepo.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if err := sqliterepo.RunDerivedStartupMaintenance(ctx, db); err != nil {
		t.Fatalf("prepare indexes: %v", err)
	}

	query, args := filteredEventSourceSQL(
		AnalyticsFilter{FromMS: 1, ToMS: 2, IncludeFailed: true},
		10,
		"p.event_id",
		"e.id",
		eventSourceOptions{MaxID: 10, UseMax: true, CodexMarkerOnly: true, ProjectionComplete: true},
	)
	var id, parent, unused int
	var plan string
	if err := db.QueryRowContext(ctx, "explain query plan "+query, args...).Scan(&id, &parent, &unused, &plan); err != nil {
		t.Fatalf("explain marker query: %v", err)
	}
	if !strings.Contains(plan, "idx_usage_monitoring_event_projection_codex_marker") {
		t.Fatalf("marker query plan = %q", plan)
	}
}
