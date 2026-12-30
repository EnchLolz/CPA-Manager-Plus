package adminauth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestResetAdminKeyGeneratesNewKey(t *testing.T) {
	st := newResetTestStore(t)
	oldCredential, err := security.NewAdminCredential("cpamp_old", "test")
	if err != nil {
		t.Fatalf("create old credential: %v", err)
	}
	if err := st.SaveAdminCredential(context.Background(), oldCredential); err != nil {
		t.Fatalf("save old credential: %v", err)
	}

	result, err := ResetAdminKey(context.Background(), st, "")
	if err != nil {
		t.Fatalf("reset admin key: %v", err)
	}
	if !result.Generated || !strings.HasPrefix(result.AdminKey, "cpamp_") {
		t.Fatalf("result = %#v", result)
	}

	credential, ok, err := st.LoadAdminCredential(context.Background())
	if err != nil || !ok {
		t.Fatalf("load credential ok=%v err=%v", ok, err)
	}
	if !security.VerifyAdminKey(credential, result.AdminKey) {
		t.Fatal("generated key does not verify")
	}
	if security.VerifyAdminKey(credential, "cpamp_old") {
		t.Fatal("old key still verifies")
	}
	if credential.Source != "cli-generated" || credential.RotatedAtMS <= 0 {
		t.Fatalf("credential metadata = %#v", credential)
	}
	if credential.CreatedAtMS != oldCredential.CreatedAtMS {
		t.Fatalf("CreatedAtMS = %d, want %d", credential.CreatedAtMS, oldCredential.CreatedAtMS)
	}
}

func TestResetAdminKeyUsesProvidedKey(t *testing.T) {
	st := newResetTestStore(t)
	const newKey = "cpamp_ResetTestKey_2026_Valid!"

	result, err := ResetAdminKey(context.Background(), st, newKey)
	if err != nil {
		t.Fatalf("reset admin key: %v", err)
	}
	if result.Generated || result.AdminKey != newKey {
		t.Fatalf("result = %#v", result)
	}

	credential, ok, err := st.LoadAdminCredential(context.Background())
	if err != nil || !ok {
		t.Fatalf("load credential ok=%v err=%v", ok, err)
	}
	if !security.VerifyAdminKey(credential, newKey) {
		t.Fatal("provided key does not verify")
	}
	if credential.Source != "cli" || credential.RotatedAtMS <= 0 {
		t.Fatalf("credential metadata = %#v", credential)
	}
}

func TestResetAdminKeyRejectsWeakProvidedKey(t *testing.T) {
	st := newResetTestStore(t)
	if _, err := ResetAdminKey(context.Background(), st, "too-short-key"); err == nil {
		t.Fatal("expected weak operator-supplied admin key to be rejected")
	}
	if _, ok, err := st.LoadAdminCredential(context.Background()); err != nil || ok {
		t.Fatalf("unexpected credential persisted on weak key rejection: ok=%v err=%v", ok, err)
	}
}

func TestResetAdminKeyRefusesUninitializedFreshStore(t *testing.T) {
	st := newResetTestStore(t)
	fs := freshstore.New(st.SQLDB())
	identity := bootstrap.FreshIdentity{
		AdmissionID:    "adm-fresh-uninit",
		InstallationID: "inst-fresh-uninit",
		Generation:     "gen-fresh-uninit",
		DatabasePath:   "/tmp/fresh-uninit.sqlite",
		OperationID:    bootstrap.OperationID("op-fresh-uninit"),
	}
	if _, err := fs.Create(context.Background(), identity, nil); err != nil {
		t.Fatalf("create fresh store: %v", err)
	}

	if _, err := ResetAdminKey(context.Background(), st, "cpamp_ResetTestKey_2026_Valid!"); !errors.Is(err, ErrFreshAdminNotInitialized) {
		t.Fatalf("err = %v, want ErrFreshAdminNotInitialized", err)
	}
	rec, err := fs.Load(context.Background())
	if err != nil {
		t.Fatalf("fresh store became unreadable after refused reset: %v", err)
	}
	if rec.Admin != nil || rec.Operation.AdminInitialized {
		t.Fatalf("fresh store should remain uninitialized: %#v", rec.Operation)
	}
}

func TestResetAdminKeyRotatesInitializedFreshStoreAndClearsSessionHashes(t *testing.T) {
	st := newResetTestStore(t)
	fs := freshstore.New(st.SQLDB())
	identity := bootstrap.FreshIdentity{
		AdmissionID:    "adm-fresh-init",
		InstallationID: "inst-fresh-init",
		Generation:     "gen-fresh-init",
		DatabasePath:   "/tmp/fresh-init.sqlite",
		OperationID:    bootstrap.OperationID("op-fresh-init"),
	}
	initialCred, err := security.NewAdminCredential("cpamp_InitialFreshKey_2026!", "fresh")
	if err != nil {
		t.Fatalf("initial credential: %v", err)
	}
	created, err := fs.Create(context.Background(), identity, &initialCred)
	if err != nil {
		t.Fatalf("create fresh store: %v", err)
	}
	seeded, err := fs.Update(context.Background(), identity, created.Operation.Revision, func(r *freshstore.Record) error {
		r.Authority.ClaimHash = "claim-hash-active"
		r.Authority.SessionHash = "session-hash-active"
		return nil
	})
	if err != nil {
		t.Fatalf("seed fresh authority hashes: %v", err)
	}

	const rotatedKey = "cpamp_RotatedFreshKey_2026!"
	result, err := ResetAdminKey(context.Background(), st, rotatedKey)
	if err != nil {
		t.Fatalf("reset initialized fresh store: %v", err)
	}
	if result.Generated || result.AdminKey != rotatedKey {
		t.Fatalf("result = %#v", result)
	}
	rec, err := fs.Load(context.Background())
	if err != nil {
		t.Fatalf("fresh store load after reset: %v", err)
	}
	if rec.Operation.Revision != seeded.Operation.Revision+1 {
		t.Fatalf("revision = %d, want %d", rec.Operation.Revision, seeded.Operation.Revision+1)
	}
	if rec.Admin == nil || !security.VerifyAdminKey(*rec.Admin, rotatedKey) {
		t.Fatal("rotated key does not verify on fresh store")
	}
	if security.VerifyAdminKey(*rec.Admin, "cpamp_InitialFreshKey_2026!") {
		t.Fatal("previous key still verifies after reset")
	}
	if rec.Authority.SessionHash != "" || rec.Authority.ClaimHash != "" {
		t.Fatalf("expected SessionHash and ClaimHash to be cleared, got %#v", rec.Authority)
	}
	if !rec.Authority.ClaimClosed {
		t.Fatal("expected ClaimClosed to remain true")
	}
}

func TestResetAdminKeyRefusesInvalidFreshStateWithoutChangingCredential(t *testing.T) {
	for _, row := range []struct{ key, value string }{
		{freshstore.OperationKey, `{"adminInitialized":true}`},
		{freshstore.AuthorityKey, `{}`},
	} {
		t.Run(row.key, func(t *testing.T) {
			ctx := context.Background()
			st := newResetTestStore(t)
			const initialKey = "cpamp_InitialFreshKey_2026!"
			cred, err := security.NewAdminCredential(initialKey, "fresh")
			if err != nil {
				t.Fatal(err)
			}
			identity := bootstrap.FreshIdentity{
				AdmissionID: "admission", InstallationID: "installation",
				Generation: "generation", DatabasePath: filepath.Join(t.TempDir(), "usage.sqlite"),
				OperationID: "op-fresh-invalid",
			}
			if _, err := freshstore.New(st.SQLDB()).Create(ctx, identity, &cred); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SQLDB().ExecContext(ctx, `update settings set value=? where key=?`, row.value, row.key); err != nil {
				t.Fatal(err)
			}
			if _, err := ResetAdminKey(ctx, st, "cpamp_RotatedFreshKey_2026!"); !errors.Is(err, freshstore.ErrNotFresh) {
				t.Fatalf("reset returned %v, want ErrNotFresh", err)
			}
			actual, ok, err := st.LoadAdminCredential(ctx)
			if err != nil || !ok || !security.VerifyAdminKey(actual, initialKey) {
				t.Fatalf("the original credential no longer verifies (found=%v, err=%v)", ok, err)
			}
		})
	}
}

func newResetTestStore(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}
