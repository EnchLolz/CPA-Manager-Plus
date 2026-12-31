package freshkeys

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
)

func digestOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func classifyTestRepo(t *testing.T) (*Repository, *sql.DB, *security.Protector) {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "manager.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = sqlite.Migrate(db); err != nil {
		t.Fatal(err)
	}
	protector, err := security.NewProtector([]byte("classify-test-key"))
	if err != nil {
		t.Fatal(err)
	}
	return New(db), db, protector
}

func seedStagedKey(t *testing.T, db *sql.DB, protector *security.Protector, secret string, lifecycle identity.Lifecycle) identity.APIKeyID {
	t.Helper()
	id, err := identity.NewAPIKeyID()
	if err != nil {
		t.Fatal(err)
	}
	requestID, err := identity.NewAPIKeyID()
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.Exec(`insert into gateway_api_key_identities(id, revision, lifecycle, created_at_ms, updated_at_ms) values (?, 1, ?, 1000, 1000)`,
		string(id), string(lifecycle)); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(`insert into fresh_client_api_keys(request_id, api_key_id, secret_ciphertext, secret_hash, masked_preview, name, name_revision, origin)
		values (?, ?, ?, ?, ?, '', 1, ?)`,
		string(requestID), string(id), ciphertext, digestOf(secret), "…"+secret[len(secret)-4:], OriginWorkspace); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

// A digest with no record is adoptable; an active record is managed; a
// superseded record, a secret-history row, a pending rotation's new secret and
// a retired source binding all read as retired.
func TestClassifySecretHashesMirrorsStageAdoptedRefusals(t *testing.T) {
	ctx := context.Background()
	r, db, protector := classifyTestRepo(t)

	activeSecret := "cpamp_sk_active_secret_value"
	seedStagedKey(t, db, protector, activeSecret, identity.LifecycleActive)

	supersededSecret := "cpamp_sk_superseded_secret_value"
	seedStagedKey(t, db, protector, supersededSecret, identity.LifecycleSuperseded)

	historySecret := "cpamp_sk_history_secret_value"
	historyKey := seedStagedKey(t, db, protector, "cpamp_sk_current_for_history", identity.LifecycleActive)
	historyEnc, err := protector.ProtectString(historySecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into fresh_client_api_key_secret_history
		(secret_hash, api_key_id, secret_ciphertext, masked_preview, origin, retired_at_ms)
		values (?, ?, ?, ?, ?, ?)`, digestOf(historySecret), string(historyKey), historyEnc, "…hist", OriginAdopted, 5); err != nil {
		t.Fatal(err)
	}

	pendingRotationSecret := "cpamp_sk_pending_rotation_secret"
	rotationKey := seedStagedKey(t, db, protector, "cpamp_sk_current_for_rotation", identity.LifecycleActive)
	rotEnc, err := protector.ProtectString(pendingRotationSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into fresh_client_api_key_rotations
		(request_id, api_key_id, old_secret_hash, new_secret_ciphertext, new_secret_hash, new_masked_preview, created_at_ms)
		values (?, ?, ?, ?, ?, ?, ?)`,
		strings.Repeat("b", 32), string(rotationKey), digestOf("old-rotation-hash"), rotEnc,
		digestOf(pendingRotationSecret), "…rota", 1); err != nil {
		t.Fatal(err)
	}

	retiredBindingSecret := "cpamp_sk_retired_binding_secret"
	retiredKey := seedStagedKey(t, db, protector, "cpamp_sk_current_for_retired_binding", identity.LifecycleActive)
	if _, err := db.ExecContext(ctx, `insert into gateway_api_key_source_bindings
		(api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
		values (?, 'external:test', ?, '1', 1000, 1000, 1500)`,
		string(retiredKey), digestOf(retiredBindingSecret)); err != nil {
		t.Fatal(err)
	}

	unboundSecret := "cpamp_sk_never_seen_secret"

	states, err := r.ClassifySecretHashes(ctx, []string{
		digestOf(activeSecret),
		digestOf(supersededSecret),
		digestOf(historySecret),
		digestOf(pendingRotationSecret),
		digestOf(retiredBindingSecret),
		digestOf(unboundSecret),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		secret string
		want   HashBindingState
	}{
		{"active", activeSecret, HashManaged},
		{"superseded", supersededSecret, HashRetired},
		{"history", historySecret, HashRetired},
		{"pending rotation", pendingRotationSecret, HashRetired},
		{"retired binding", retiredBindingSecret, HashRetired},
		{"unseen", unboundSecret, HashUnbound},
	} {
		if got := states[digestOf(tc.secret)]; got != tc.want {
			t.Fatalf("%s: state = %d, want %d", tc.name, got, tc.want)
		}
	}
	// The convenience predicate agrees with the state table.
	adoptable, err := r.IsAdoptableHash(ctx, digestOf(unboundSecret))
	if err != nil || !adoptable {
		t.Fatalf("IsAdoptableHash(unseen) = %v, %v", adoptable, err)
	}
	adoptable, err = r.IsAdoptableHash(ctx, digestOf(activeSecret))
	if err != nil || adoptable {
		t.Fatalf("IsAdoptableHash(active) = %v, %v, want false", adoptable, err)
	}
}

// A legacy alias equal to the secret itself must not become the adopted key's
// name; the default empty name is kept instead.
func TestStageAdoptedSuppressesSecretEquivalentAlias(t *testing.T) {
	ctx := context.Background()
	r, db, protector := classifyTestRepo(t)
	secret := "cpamp_sk_alias_is_secret_digest" + strings.Repeat("z", 20)
	if _, err := db.ExecContext(ctx, `insert into api_key_aliases (api_key_hash, alias, updated_at_ms) values (?, ?, ?)`,
		digestOf(secret), "  "+secret+"  ", 1); err != nil {
		t.Fatal(err)
	}
	reqID, err := identity.NewAPIKeyID()
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := identity.NewAPIKeyID()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	candidate := Record{
		RequestID:  string(reqID),
		Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
		Ciphertext: enc,
		Hash:       digestOf(secret),
		Preview:    "…" + secret[len(secret)-4:],
		Origin:     OriginAdopted,
	}
	records, _, err := r.StageAdoptedResult(ctx, []Record{candidate}, "external:test")
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Name != "" {
		t.Fatalf("secret-equivalent alias leaked into name: %q", records[0].Name)
	}
}

// A malformed pre-existing binding (active row with a missing identity) is
// refused by both the classifier and StageAdopted, so the summary never marks an
// adoptable key the registration would refuse.
func TestClassifyAndStageAgreeOnMalformedBinding(t *testing.T) {
	ctx := context.Background()
	r, db, protector := classifyTestRepo(t)
	secret := "cpamp_sk_malformed_binding_secret"
	hash := digestOf(secret)
	// An active binding whose identity is already superseded: malformed state
	// that neither the classifier nor StageAdopted may accept as fresh.
	supersededID := strings.Repeat("d", 32)
	if _, err := db.ExecContext(ctx, `insert into gateway_api_key_identities
		(id, revision, lifecycle, created_at_ms, updated_at_ms) values (?, 1, 'superseded', 1000, 1000)`, supersededID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into gateway_api_key_source_bindings
		(api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
		values (?, 'external:test', ?, '1', 1000, 1000, null)`,
		supersededID, hash); err != nil {
		t.Fatal(err)
	}
	state, err := r.ClassifySecretHash(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if state != HashRetired {
		t.Fatalf("classify malformed binding = %d, want HashRetired", state)
	}

	reqID, _ := identity.NewAPIKeyID()
	keyID, _ := identity.NewAPIKeyID()
	enc, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	_, _, stageErr := r.StageAdoptedResult(ctx, []Record{{
		RequestID:  string(reqID),
		Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
		Ciphertext: enc,
		Hash:       hash,
		Preview:    "…cret",
		Origin:     OriginAdopted,
	}}, "external:test")
	if stageErr == nil {
		t.Fatal("StageAdopted accepted a malformed binding the classifier refused")
	}
}

// StageAdoptedResult counts only newly inserted records; a replayed existing
// identity is not counted as inserted.
func TestStageAdoptedResultReportsInsertedCount(t *testing.T) {
	ctx := context.Background()
	r, _, protector := classifyTestRepo(t)
	secret := "cpamp_sk_inserted_count_secret"
	enc, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	makeCandidate := func() Record {
		reqID, _ := identity.NewAPIKeyID()
		keyID, _ := identity.NewAPIKeyID()
		return Record{
			RequestID:  string(reqID),
			Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
			Ciphertext: enc,
			Hash:       digestOf(secret),
			Preview:    "…cret",
			Origin:     OriginAdopted,
		}
	}
	if _, inserted, err := r.StageAdoptedResult(ctx, []Record{makeCandidate()}, "external:test"); err != nil || inserted != 1 {
		t.Fatalf("first register inserted=%d err=%v, want 1", inserted, err)
	}
	if _, inserted, err := r.StageAdoptedResult(ctx, []Record{makeCandidate()}, "external:test"); err != nil || inserted != 0 {
		t.Fatalf("replay inserted=%d err=%v, want 0", inserted, err)
	}
}

// An active binding whose time window is inverted (last_seen before first_seen)
// is malformed: the classifier must not call the digest adoptable and
// StageAdopted must refuse it, with no record inserted.
func TestClassifyAndStageRefuseInvertedActiveBindingWindow(t *testing.T) {
	ctx := context.Background()
	r, db, protector := classifyTestRepo(t)
	secret := "cpamp_sk_inverted_binding_window_secret"
	hash := digestOf(secret)
	boundID, err := identity.NewAPIKeyID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into gateway_api_key_identities
		(id, revision, lifecycle, created_at_ms, updated_at_ms) values (?, 1, 'active', 1000, 1000)`,
		string(boundID)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `insert into gateway_api_key_source_bindings
		(api_key_id, runtime_identity, api_key_hash, observed_runtime_generation, first_seen_at_ms, last_seen_at_ms, retired_at_ms)
		values (?, 'external:test', ?, '1', 2000, 1000, null)`,
		string(boundID), hash); err != nil {
		t.Fatal(err)
	}
	state, err := r.ClassifySecretHash(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if state != HashRetired {
		t.Fatalf("classify inverted window = %d, want HashRetired", state)
	}
	reqID, _ := identity.NewAPIKeyID()
	keyID, _ := identity.NewAPIKeyID()
	enc, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, stageErr := r.StageAdoptedResult(ctx, []Record{{
		RequestID:  string(reqID),
		Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
		Ciphertext: enc,
		Hash:       hash,
		Preview:    "…cret",
		Origin:     OriginAdopted,
	}}, "external:test"); stageErr == nil {
		t.Fatal("StageAdopted accepted a binding the classifier refused")
	}
	var count int
	if err := db.QueryRowContext(ctx, "select count(*) from fresh_client_api_keys where secret_hash = ?", hash).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rows after refused stage = %d, want 0", count)
	}
}

// StageAdoptedWithCommitCheck runs the fence inside the insert transaction:
// when the fence refuses, every insert rolls back and nothing is committed.
func TestStageAdoptedCommitFenceRollsBackInserts(t *testing.T) {
	ctx := context.Background()
	r, db, protector := classifyTestRepo(t)
	secret := "cpamp_sk_commit_fence_rollback_secret"
	hash := digestOf(secret)
	reqID, _ := identity.NewAPIKeyID()
	keyID, _ := identity.NewAPIKeyID()
	enc, err := protector.ProtectString(secret)
	if err != nil {
		t.Fatal(err)
	}
	fenceErr := errors.New("fence refused")
	_, inserted, err := r.StageAdoptedWithCommitCheck(ctx, []Record{{
		RequestID:  string(reqID),
		Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
		Ciphertext: enc,
		Hash:       hash,
		Preview:    "…cret",
		Origin:     OriginAdopted,
	}}, "external:test", func(context.Context, *sql.Tx) error { return fenceErr })
	if !errors.Is(err, fenceErr) {
		t.Fatalf("commit fence error = %v, want %v", err, fenceErr)
	}
	if inserted != 0 {
		t.Fatalf("inserted count after fence refusal = %d, want 0", inserted)
	}
	var count int
	if err := db.QueryRowContext(ctx, "select count(*) from fresh_client_api_keys where secret_hash = ?", hash).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rows committed after fence refusal = %d, want 0", count)
	}
	// The same candidate is registerable once the fence allows it.
	_, inserted, err = r.StageAdoptedWithCommitCheck(ctx, []Record{{
		RequestID:  string(reqID),
		Identity:   identity.APIKeyIdentity{ID: keyID, Revision: 1, Lifecycle: identity.LifecycleActive, CreatedAtMS: 1000, UpdatedAtMS: 1000},
		Ciphertext: enc,
		Hash:       hash,
		Preview:    "…cret",
		Origin:     OriginAdopted,
	}}, "external:test", func(context.Context, *sql.Tx) error { return nil })
	if err != nil || inserted != 1 {
		t.Fatalf("allowed retry inserted=%d err=%v, want 1", inserted, err)
	}
}
