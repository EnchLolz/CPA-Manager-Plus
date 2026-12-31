package adminauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const adminCredentialSettingKey = "admin_credential_v1"

// ErrFreshAdminNotInitialized reports that a Fresh installation has not
// completed its initial admin setup and cannot reset the admin key yet.
var ErrFreshAdminNotInitialized = errors.New("fresh installation has not completed initial admin setup; run cpamp initialize first")

type ResetAdminKeyResult struct {
	AdminKey  string
	Generated bool
}

func ResetAdminKey(ctx context.Context, st *store.Store, adminKey string) (ResetAdminKeyResult, error) {
	adminKey = strings.TrimSpace(adminKey)
	generated := false
	source := "cli"
	if adminKey == "" {
		value, err := security.GenerateAdminKey()
		if err != nil {
			return ResetAdminKeyResult{}, err
		}
		adminKey = value
		generated = true
		source = "cli-generated"
	} else if err := security.ValidateFreshAdminKey(adminKey); err != nil {
		return ResetAdminKeyResult{}, err
	}

	credential, err := security.NewAdminCredential(adminKey, source)
	if err != nil {
		return ResetAdminKeyResult{}, err
	}

	handledFresh, err := resetFreshAdminKeyIfPresent(ctx, st.SQLDB(), credential)
	if err != nil {
		return ResetAdminKeyResult{}, err
	}
	if handledFresh {
		return ResetAdminKeyResult{AdminKey: adminKey, Generated: generated}, nil
	}

	if existing, ok, err := st.LoadAdminCredential(ctx); err != nil {
		return ResetAdminKeyResult{}, err
	} else if ok && existing.CreatedAtMS > 0 {
		credential.CreatedAtMS = existing.CreatedAtMS
	}
	credential.RotatedAtMS = time.Now().UnixMilli()
	if err := st.SaveAdminCredential(ctx, credential); err != nil {
		return ResetAdminKeyResult{}, err
	}
	return ResetAdminKeyResult{AdminKey: adminKey, Generated: generated}, nil
}

func resetFreshAdminKeyIfPresent(ctx context.Context, db *sql.DB, credential model.AdminCredential) (bool, error) {
	if db == nil {
		return false, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var freshPresent bool
	if err := tx.QueryRowContext(ctx,
		`select exists (select 1 from settings where key in (?, ?))`,
		freshstore.OperationKey, freshstore.AuthorityKey,
	).Scan(&freshPresent); err != nil {
		return false, err
	}
	if !freshPresent {
		return false, nil
	}
	loader, ok := freshstore.New(db).(interface {
		LoadTx(context.Context, *sql.Tx) (freshstore.Record, error)
	})
	if !ok {
		return false, freshstore.ErrNotFresh
	}
	record, err := loader.LoadTx(ctx, tx)
	if err != nil {
		return false, err
	}
	if !record.Operation.AdminInitialized {
		return false, ErrFreshAdminNotInitialized
	}
	if record.Operation.Revision == math.MaxUint64 {
		return false, freshstore.ErrConflict
	}
	// Advance the revision so a request holding a prior snapshot cannot commit.
	record.Operation.Revision++
	nowMS := time.Now().UnixMilli()
	if record.Admin.CreatedAtMS > 0 {
		credential.CreatedAtMS = record.Admin.CreatedAtMS
	}
	credential.RotatedAtMS = nowMS
	record.Authority.SessionHash = ""
	record.Authority.ClaimHash = ""

	credBytes, err := json.Marshal(credential)
	if err != nil {
		return false, err
	}
	authBytes, err := json.Marshal(record.Authority)
	if err != nil {
		return false, err
	}
	opBytes, err := json.Marshal(record.Operation)
	if err != nil {
		return false, err
	}
	const upsertSQL = `insert into settings(key, value, updated_at_ms)
		values(?, ?, ?)
		on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`
	if _, err := tx.ExecContext(ctx, upsertSQL, adminCredentialSettingKey, string(credBytes), nowMS); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, upsertSQL, freshstore.AuthorityKey, string(authBytes), nowMS); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, upsertSQL, freshstore.OperationKey, string(opBytes), nowMS); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
