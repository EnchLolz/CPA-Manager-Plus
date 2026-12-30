package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	upgradeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/upgrade"
)

// verifyLinuxUserExternalDatabaseReadOnly inspects an existing SQLite database
// strictly read-only (O(1) key/row checks, zero writes, zero migrations, zero
// full-DB copies) before writable open so a Managed or inference-bound
// database is never opened writable or migrated under linux-user-external.
func verifyLinuxUserExternalDatabaseReadOnly(ctx context.Context, dbPath string) error {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return nil
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat database %s for user-external precheck: %w", trimmed, err)
	}
	if info.Size() == 0 {
		return nil
	}

	params := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(ON)"},
	}
	if walInfo, walErr := os.Stat(trimmed + "-wal"); walErr != nil || walInfo.Size() == 0 {
		params.Set("immutable", "1")
	}
	dsn := "file:" + filepath.ToSlash(trimmed) + "?" + params.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open database read-only for user-external precheck: %w", err)
	}
	defer db.Close()

	// 1. Check Fresh operation record (settings.fresh_operation_v1).
	var freshRaw string
	err = db.QueryRowContext(ctx, `select value from settings where key = ?`, freshstore.OperationKey).Scan(&freshRaw)
	if err == nil {
		var op bootstrap.FreshOperation
		if unmarshalErr := json.Unmarshal([]byte(freshRaw), &op); unmarshalErr != nil {
			return fmt.Errorf("refusing to open unreadable Fresh record under linux-user-external: %w", unmarshalErr)
		}
		if err := validateFreshOpForLinuxUserExternal(op); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) && !strings.Contains(strings.ToLower(err.Error()), "no such table") {
		return fmt.Errorf("read Fresh record for user-external precheck: %w", err)
	}

	// 2. Check Upgrade operation record (upgrade_operations id=1).
	rec, found, err := upgradeservice.ReadRecordFrom(ctx, db)
	if err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return fmt.Errorf("read Upgrade record for user-external precheck: %w", err)
		}
	} else if found {
		if rec.Stage == model.UpgradeStageCPAImport {
			return errors.New("refusing to open a Managed upgrade database (stage cpa_import) under linux-user-external deployment profile")
		}
		if strings.TrimSpace(rec.InferenceBasePath) != "" || rec.SharedEntry || rec.InferenceCommitted {
			return errors.New("refusing to open an inference-routed upgrade database under linux-user-external deployment profile")
		}
		if len(rec.Verification) > 0 {
			var ver model.UpgradeVerification
			if json.Unmarshal(rec.Verification, &ver) == nil && strings.EqualFold(strings.TrimSpace(ver.TargetMode), model.UpgradeTargetManaged) {
				return errors.New("refusing to open a Managed upgraded database under linux-user-external deployment profile")
			}
		}
	}
	return nil
}

func validateFreshOpForLinuxUserExternal(op bootstrap.FreshOperation) error {
	if op.Strategy.Strategy != "" && op.Strategy.Strategy != bootstrap.ConnectExternal {
		return fmt.Errorf("refusing to open a %s installation under linux-user-external deployment profile", op.Strategy.Strategy)
	}
	if strings.TrimSpace(op.Routing.InferenceTarget) != "" ||
		strings.TrimSpace(op.Routing.DraftInferenceBasePath) != "" ||
		op.Routing.SharedEntry ||
		op.Routing.DraftSharedEntry {
		return errors.New("refusing to open a Fresh installation with inference or shared-entry routing under linux-user-external deployment profile")
	}
	return nil
}
