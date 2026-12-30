package upgrade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

type rollbackUsageCheckOutput struct {
	Stage         string `json:"stage,omitempty"`
	V1Events      int64  `json:"v1_events"`
	V1Tokens      int64  `json:"v1_tokens"`
	V2Events      int64  `json:"v2_events"`
	V2Tokens      int64  `json:"v2_tokens"`
	NewV2Events   int64  `json:"new_v2_events"`
	NewV2Tokens   int64  `json:"new_v2_tokens"`
	HasNewV2Usage bool   `json:"has_new_v2_usage"`
}

type usageSnapshot struct {
	Events      int64
	Tokens      int64
	Sequence int64
	Stage    string
	Record   *model.UpgradeOperation
}

func runRollbackCheck(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("upgrade rollback-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	legacy := flags.String("legacy", "", "1.x source data directory (usage.sqlite)")
	target := flags.String("target", "", "v2 data directory (usage.sqlite)")
	bundle := flags.String("bundle", "", "optional backup bundle directory to verify read-only against the recorded upgrade operation")
	asJSON := flags.Bool("json", false, "print the result as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*legacy) == "" || strings.TrimSpace(*target) == "" {
		return fmt.Errorf("%w: --legacy <dir> and --target <dir> are required", ErrUsage)
	}

	v1DB := filepath.Join(strings.TrimSpace(*legacy), upgradeservice.SourceDatabaseName)
	v2DB := filepath.Join(strings.TrimSpace(*target), upgradeservice.SourceDatabaseName)

	if err := upgradeservice.ValidateScratchRoots("",
		upgradeservice.ScratchRoot{Label: "the legacy source root", Dir: *legacy},
		upgradeservice.ScratchRoot{Label: "the target root", Dir: *target},
		upgradeservice.ScratchRoot{Label: "the backup directory", Dir: strings.TrimSpace(*bundle)},
	); err != nil {
		return err
	}
	v1Snap, err := readUsageTotalsReadOnly(ctx, v1DB, false)
	if err != nil {
		return fmt.Errorf("inspect 1.x source usage: %w", err)
	}
	v2Snap, err := readUsageTotalsReadOnly(ctx, v2DB, true)
	if err != nil {
		return fmt.Errorf("inspect v2 target usage: %w", err)
	}
	if bundleDir := strings.TrimSpace(*bundle); bundleDir != "" {
		if v2Snap.Record == nil {
			return errors.New("v2 database has no recorded upgrade operation; refusing rollback against an unrelated store")
		}
		if err := upgradeservice.VerifySourceAndBackupBinding(ctx, *legacy, bundleDir, *v2Snap.Record, true); err != nil {
			return err
		}
	}

	newEvents := v2Snap.Events - v1Snap.Events
	if newEvents < 0 {
		newEvents = 0
	}
	newTokens := v2Snap.Tokens - v1Snap.Tokens
	if newTokens < 0 {
		newTokens = 0
	}
	// Copy-in preserves the AUTOINCREMENT high-water mark. Unlike live-row
	// counts it still advances when history is deferred or later purged.
	hasNew := newEvents > 0 || newTokens > 0 || v2Snap.Sequence > v1Snap.Sequence

	out := rollbackUsageCheckOutput{
		Stage:         v2Snap.Stage,
		V1Events:      v1Snap.Events,
		V1Tokens:      v1Snap.Tokens,
		V2Events:      v2Snap.Events,
		V2Tokens:      v2Snap.Tokens,
		NewV2Events:   newEvents,
		NewV2Tokens:   newTokens,
		HasNewV2Usage: hasNew,
	}

	if *asJSON {
		return json.NewEncoder(stdout).Encode(out)
	}
	_, _ = fmt.Fprintf(stdout, "v1 usage: %d events, %d tokens\n", out.V1Events, out.V1Tokens)
	_, _ = fmt.Fprintf(stdout, "v2 usage: %d events, %d tokens\n", out.V2Events, out.V2Tokens)
	if out.Stage != "" {
		_, _ = fmt.Fprintf(stdout, "upgrade stage: %s\n", out.Stage)
	}
	if out.HasNewV2Usage {
		_, _ = fmt.Fprintf(stdout, "new v2 usage since migration: +%d events, +%d tokens\n", out.NewV2Events, out.NewV2Tokens)
	} else {
		_, _ = fmt.Fprintln(stdout, "new v2 usage since migration: none")
	}
	return nil
}

func readUsageTotalsReadOnly(ctx context.Context, dbPath string, readStage bool) (usageSnapshot, error) {
	info, err := os.Stat(dbPath)
	if err != nil {
		return usageSnapshot{}, err
	}
	if info.Size() == 0 {
		return usageSnapshot{}, fmt.Errorf("database %s is empty", dbPath)
	}
	var result usageSnapshot
	err = upgradeservice.WithSnapshotRetry(ctx, upgradeservice.OpenSnapshot, dbPath, "", func(snapshot *upgradeservice.Snapshot) error {
		db := snapshot.DB()
		var snap usageSnapshot
		if err := db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(total_tokens), 0) FROM usage_events`).Scan(&snap.Events, &snap.Tokens); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'usage_events'`).Scan(&snap.Sequence); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if readStage {
			rec, found, err := upgradeservice.ReadRecordFrom(ctx, db)
			if err != nil {
				return err
			}
			if found {
				snap.Stage = string(rec.Stage)
				recCopy := rec
				snap.Record = &recCopy
			}
		}
		result = snap
		return nil
	})
	return result, err
}
