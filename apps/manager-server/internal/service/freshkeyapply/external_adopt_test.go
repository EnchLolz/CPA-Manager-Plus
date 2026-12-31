package freshkeyapply

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	repo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshkeys"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeys"
)

func (h *externalHarness) repo() *repo.Repository {
	return repo.New(h.db)
}

// insertSecretHistory records oldSecret as the retired secret of keyID, the
// shape a rotated-out credential has after its rotation commits. A user's CPA
// re-adding that retired secret must not be adoptable again.
func (h *externalHarness) insertSecretHistory(t *testing.T, keyID, oldSecret, nextSecret string) {
	t.Helper()
	enc, err := h.protector.ProtectString(oldSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.ExecContext(context.Background(), `insert into fresh_client_api_key_secret_history
		(secret_hash, api_key_id, secret_ciphertext, masked_preview, origin, retired_at_ms, retired_by_request_id, next_secret_hash)
		values (?, ?, ?, ?, ?, ?, ?, ?)`,
		freshkeys.SecretDigest(oldSecret), keyID, enc, model.MaskedImportedClientKey(oldSecret),
		repo.OriginWorkspace, 5, strings.Repeat("4", 32), freshkeys.SecretDigest(nextSecret)); err != nil {
		t.Fatal(err)
	}
}

// insertPendingRotation records a staged rotation candidate whose new secret
// hash is unadoptable until the rotation settles.
func (h *externalHarness) insertPendingRotation(t *testing.T, keyID, candidateSecret string) {
	t.Helper()
	enc, err := h.protector.ProtectString(candidateSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.ExecContext(context.Background(), `insert into fresh_client_api_key_rotations
		(request_id, api_key_id, old_secret_hash, new_secret_ciphertext, new_secret_hash, new_masked_preview, created_at_ms)
		values (?, ?, ?, ?, ?, ?, ?)`,
		strings.Repeat("9", 32), keyID, freshkeys.SecretDigest("unused-old"), enc,
		freshkeys.SecretDigest(candidateSecret), model.MaskedImportedClientKey(candidateSecret), 1); err != nil {
		t.Fatal(err)
	}
}

// Every External credential is partitioned once: managed keys are ignored,
// retired/history/rotation/admin keys are skipped and counted, and the rest are
// adoptable with a masked preview and in snapshot order.
func TestClassifyExternalKeysPartitionsEveryCategory(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	// One managed key the workspace already owns and the CPA carries.
	managedID, managedSecret := harness.staged(t, strings.Repeat("1", 32))
	if _, err := harness.service.Apply(ctx, managedID, 1); err != nil {
		t.Fatal(err)
	}
	// A rotated-out secret in secret history, re-added to the user's CPA out of
	// band, plus a rotation candidate's new secret that is still pending.
	rotatedID, _ := harness.staged(t, strings.Repeat("2", 32))
	retiredSecret := "external-retired-secret"
	harness.insertSecretHistory(t, rotatedID, retiredSecret, "external-rotated-next")
	pendingRotationSecret := "external-pending-rotation-secret"
	harness.insertPendingRotation(t, rotatedID, pendingRotationSecret)

	adminSecret := "external-admin-matches-manager-admin"
	adoptableOne := "external-adoptable-one"
	adoptableTwo := "external-adoptable-two"
	harness.cpa.keys = []string{
		adoptableOne,
		managedSecret,
		retiredSecret,
		pendingRotationSecret,
		adminSecret,
		adoptableTwo,
		adoptableOne, // duplicate in the user's config file
	}
	matcher := func(secret string) (bool, error) { return secret == adminSecret, nil }

	_, bySecret, _, err := harness.keys.ActiveSecretMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	classified, err := classifyExternalKeys(ctx, harness.repo(), bySecret, harness.cpa.keys, matcher)
	if err != nil {
		t.Fatal(err)
	}
	if classified.alreadyManaged != 1 {
		t.Fatalf("alreadyManaged = %d, want 1", classified.alreadyManaged)
	}
	if len(classified.eligible) != 2 || classified.eligible[0] != adoptableOne || classified.eligible[1] != adoptableTwo {
		t.Fatalf("eligible = %#v, want the two adoptable keys in snapshot order", classified.eligible)
	}
	if classified.skippedRetired != 2 {
		t.Fatalf("skippedRetired = %d, want 2 (secret history + pending rotation)", classified.skippedRetired)
	}
	if classified.skippedAdmin != 1 {
		t.Fatalf("skippedAdmin = %d, want 1", classified.skippedAdmin)
	}
	if len(classified.previews) != 2 || classified.previews[0] == adoptableOne || classified.previews[1] == adoptableTwo {
		t.Fatalf("previews leaked plaintext or were wrong: %#v", classified.previews)
	}
	if want := model.MaskedImportedClientKey(adoptableOne); classified.previews[0] != want {
		t.Fatalf("preview = %q, want %q", classified.previews[0], want)
	}
}

// The one-click adopt registers every adoptable External key locally with
// Origin: adopted, never writes the user's CPA, and is idempotent on retry.
func TestAdoptExternalKeysRegistersLocallyWithoutWritingCPA(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	adminSecret := "external-admin-matches-manager-admin"
	adoptableOne := "external-adoptable-one"
	adoptableTwo := "external-adoptable-two"
	harness.cpa.keys = []string{adoptableOne, adoptableTwo}
	harness.cpa.authKeys = append([]string(nil), adoptableOne, adoptableTwo)
	matcher := func(secret string) (bool, error) { return secret == adminSecret, nil }

	result, err := harness.service.AdoptExternalKeys(ctx, 1, matcher)
	if err != nil {
		t.Fatalf("adopt = %+v %v", result, err)
	}
	if result.AdoptedCount != 2 || result.AlreadyManagedCount != 0 ||
		result.SkippedRetiredCount != 0 || result.SkippedAdminKeyCount != 0 {
		t.Fatalf("adopt result = %+v", result)
	}
	if harness.cpa.writes != 0 {
		t.Fatalf("adopt wrote the user's CPA %d times, want 0", harness.cpa.writes)
	}
	listed, err := harness.keys.List(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("workspace list = %#v %v", listed, err)
	}
	for _, key := range listed {
		if key.Origin != repo.OriginAdopted || key.Lifecycle != "active" {
			t.Fatalf("adopted key %+v is not an active adopted record", key)
		}
		if key.MaskedPreview == adoptableOne || key.MaskedPreview == adoptableTwo {
			t.Fatalf("adopted key preview leaked plaintext: %q", key.MaskedPreview)
		}
	}

	// The second call is idempotent: every key is now already managed.
	again, err := harness.service.AdoptExternalKeys(ctx, 1, matcher)
	if err != nil {
		t.Fatalf("second adopt = %+v %v", again, err)
	}
	if again.AdoptedCount != 0 || again.AlreadyManagedCount != 2 {
		t.Fatalf("second adopt = %+v, want 0 adopted / 2 already managed", again)
	}
	if harness.cpa.writes != 0 {
		t.Fatalf("idempotent retry wrote the user's CPA %d times", harness.cpa.writes)
	}
}

// A journaled operation that is still in flight refuses the adopt with a
// conflict, never a local registration that would race the pending write.
func TestAdoptExternalKeysRefusesWhileAnOperationIsInFlight(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	harness.cpa.keys = []string{"external-adoptable-one"}
	harness.cpa.authKeys = append([]string(nil), harness.cpa.keys...)
	target, _ := harness.staged(t, strings.Repeat("3", 32))
	keeper, _ := harness.staged(t, strings.Repeat("4", 32))
	if _, err := harness.service.Apply(ctx, target, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.service.Apply(ctx, keeper, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.service.Prepare(ctx, strings.Repeat("5", 32), target, keeper, "revoke", 1); err != nil {
		t.Fatalf("prepare in-flight operation: %v", err)
	}
	if _, err := harness.service.AdoptExternalKeys(ctx, 1, nil); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("adopt during in-flight operation = %v, want repo.ErrConflict", err)
	}
}

// An adopted key reads back effective_observed through the normal observed list
// because the user's CPA already carries it.
func TestAdoptedExternalKeyObservesEffective(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	secret := "external-adoptable-one"
	harness.cpa.keys = []string{secret}
	harness.cpa.authKeys = append([]string(nil), secret)
	if _, err := harness.service.AdoptExternalKeys(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	observed, unverified, err := harness.service.ObservedKeyList(ctx, 1)
	if err != nil || unverified {
		t.Fatalf("observed list = unverified=%v err=%v", unverified, err)
	}
	if len(observed) != 1 || observed[0].Origin != repo.OriginAdopted || observed[0].RuntimeState != "effective_observed" {
		t.Fatalf("observed adopted key = %+v", observed)
	}
}

// The GET summary is built from the same snapshot the list read already made:
// no extra CPA request, and nil when there is nothing to surface.
func TestExternalListWithUnmanagedSummaryUsesOneSnapshot(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	harness.cpa.keys = []string{"external-adoptable-one"}
	harness.cpa.authKeys = append([]string(nil), harness.cpa.keys...)
	before := harness.cpa.modelHits
	listed, unverified, summary, err := harness.service.ObservedExternalKeyListWithUnmanaged(ctx, 1, nil)
	if err != nil || unverified || len(listed) != 0 {
		t.Fatalf("list = %d unverified=%v err=%v", len(listed), unverified, err)
	}
	if summary == nil || summary.AdoptableCount != 1 || len(summary.Previews) != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.Previews[0] == "external-adoptable-one" {
		t.Fatal("summary preview leaked plaintext")
	}
	if harness.cpa.modelHits != before {
		t.Fatalf("summary triggered %d extra /v1/models hits", harness.cpa.modelHits-before)
	}

	// With every key managed the summary is nil: the banner disappears.
	if _, err := harness.service.AdoptExternalKeys(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	_, _, summary, err = harness.service.ObservedExternalKeyListWithUnmanaged(ctx, 1, nil)
	if err != nil || summary != nil {
		t.Fatalf("summary after adopt = %+v err=%v, want nil", summary, err)
	}
}

// An admin-matching External key is skipped and never registered.
func TestAdoptExternalKeysSkipsAdminKey(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	adminSecret := "external-admin-matches-manager-admin"
	harness.cpa.keys = []string{adminSecret, "external-adoptable-one"}
	harness.cpa.authKeys = append([]string(nil), harness.cpa.keys...)
	matcher := func(secret string) (bool, error) { return secret == adminSecret, nil }
	result, err := harness.service.AdoptExternalKeys(ctx, 1, matcher)
	if err != nil {
		t.Fatal(err)
	}
	if result.AdoptedCount != 1 || result.SkippedAdminKeyCount != 1 {
		t.Fatalf("adopt result = %+v, want 1 adopted / 1 admin-skipped", result)
	}
	listed, err := harness.keys.List(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("workspace list = %#v %v", listed, err)
	}
	if listed[0].MaskedPreview == adminSecret {
		t.Fatal("admin secret was registered")
	}
}

// An adopted key inherits the legacy api_key_aliases name for its digest, the
// same way a one-shot adoption completion names the destination's keys.
func TestAdoptExternalKeysInheritsLegacyAlias(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	secret := "external-adoptable-one"
	harness.cpa.keys = []string{secret}
	harness.cpa.authKeys = append([]string(nil), secret)
	if _, err := harness.db.ExecContext(ctx,
		`insert into api_key_aliases (api_key_hash, alias, updated_at_ms) values (?, ?, ?)`,
		freshkeys.SecretDigest(secret), "Desktop client", 1); err != nil {
		t.Fatal(err)
	}
	result, err := harness.service.AdoptExternalKeys(ctx, 1, nil)
	if err != nil || result.AdoptedCount != 1 {
		t.Fatalf("adopt = %+v err=%v", result, err)
	}
	listed, err := harness.keys.List(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("list = %#v err=%v", listed, err)
	}
	if listed[0].Name != "Desktop client" || listed[0].NameRevision != 2 {
		t.Fatalf("adopted key did not inherit alias: name=%q revision=%d", listed[0].Name, listed[0].NameRevision)
	}
}

// A skipped-only summary serializes an empty previews array instead of omitting
// the field, so the page can rely on one wire shape.
func TestExternalUnmanagedSummarySkippedOnlySerializesEmptyPreviews(t *testing.T) {
	summary := externalKeyClassification{
		skippedRetired: 2,
		skippedAdmin:   1,
	}.summary()
	if summary == nil {
		t.Fatal("skipped-only classification projected to nil summary")
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if got := string(wire["previews"]); got != "[]" {
		t.Fatalf("previews wire = %s, want []", got)
	}
	if string(wire["adoptableCount"]) != "0" || string(wire["skippedRetiredCount"]) != "2" || string(wire["skippedAdminKeyCount"]) != "1" {
		t.Fatalf("wire = %s", encoded)
	}
}

// The target is re-verified immediately before registration: if the External
// authority reports a different identity/generation between the snapshot and
// the commit, the adopt fails closed and registers nothing.
func TestAdoptExternalKeysFailsClosedWhenTargetMovesBeforeRegistration(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	harness.cpa.keys = []string{"external-adoptable-one"}
	harness.cpa.authKeys = append([]string(nil), harness.cpa.keys...)
	baseSource := harness.service.externalSource
	moves := 0
	harness.service.externalSource = func(ctx context.Context) (ExternalInstall, error) {
		install, err := baseSource(ctx)
		if err != nil {
			return install, err
		}
		moves++
		// The first resolution (before the snapshot) succeeds; the re-check right
		// before registration reports a moved target.
		if moves >= 2 {
			install.Identity = ExternalIdentity("https://moved.example-cpa.test")
			install.BaseURL = "https://moved.example-cpa.test"
		}
		return install, nil
	}
	_, err := harness.service.AdoptExternalKeys(ctx, 1, nil)
	if err == nil {
		t.Fatal("adopt across a target move succeeded, want failure")
	}
	if moves < 2 {
		t.Fatalf("target was not re-verified before registration (resolutions=%d)", moves)
	}
	listed, listErr := harness.keys.List(ctx)
	if listErr != nil || len(listed) != 0 {
		t.Fatalf("keys after failed adopt = %#v %v, want none", listed, listErr)
	}
	if harness.cpa.writes != 0 {
		t.Fatalf("failed adopt wrote the user's CPA %d times", harness.cpa.writes)
	}
}

// An adopt never uses RegisterAdopted's best-effort runtime identity: an empty
// verified identity fails closed instead of registering an unbound record.
func TestAdoptExternalKeysRequiresVerifiedIdentity(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	harness.cpa.keys = []string{"external-adoptable-one"}
	harness.cpa.authKeys = append([]string(nil), harness.cpa.keys...)
	baseSource := harness.service.externalSource
	harness.service.externalSource = func(ctx context.Context) (ExternalInstall, error) {
		install, err := baseSource(ctx)
		if err != nil {
			return install, err
		}
		install.Identity = ""
		return install, nil
	}
	if _, err := harness.service.AdoptExternalKeys(ctx, 1, nil); !errors.Is(err, ErrExternalUnavailable) {
		t.Fatalf("adopt with empty verified identity = %v, want ErrExternalUnavailable", err)
	}
	listed, listErr := harness.keys.List(ctx)
	if listErr != nil || len(listed) != 0 {
		t.Fatalf("keys after refused adopt = %#v %v, want none", listed, listErr)
	}
}

// A commit fence that refuses (for example because the External target moved
// between the snapshot and the local commit) aborts the registration inside the
// transaction: the adopted keys are not committed and the error is surfaced.
func TestAdoptExternalKeysCommitFenceFailureRollsBackRegistration(t *testing.T) {
	ctx := context.Background()
	harness := newExternalHarness(t)
	adoptable := "external-adoptable-fenced"
	harness.cpa.keys = []string{adoptable}
	harness.cpa.authKeys = []string{adoptable}
	fenceErr := errors.New("external target moved before commit")
	fenced := 0
	harness.service.SetExternalCommitFence(func(_ context.Context, _ *sql.Tx, expected ExternalInstall) error {
		fenced++
		if expected.Identity == "" || expected.Checkpoint != 1 {
			t.Errorf("fence expected target = %+v, want identity and checkpoint 1", expected)
		}
		return fenceErr
	})
	_, err := harness.service.AdoptExternalKeys(ctx, 1, func(string) (bool, error) { return false, nil })
	if !errors.Is(err, fenceErr) {
		t.Fatalf("fenced adopt err = %v, want %v", err, fenceErr)
	}
	if fenced != 1 {
		t.Fatalf("fence calls = %d, want 1", fenced)
	}
	listed, err := harness.keys.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 0 {
		t.Fatalf("keys after refused fence = %#v, want none committed", listed)
	}
}
