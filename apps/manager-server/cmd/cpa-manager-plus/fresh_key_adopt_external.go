package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	repo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshkeys"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
)

// writeExternalAdoptError maps the closed refusal table of
// POST api-keys/adopt-external to the same status and code the sibling key
// routes already speak. An unexpected failure collapses to a bare 503 and never
// echoes a database, decryption or upstream error.
func writeExternalAdoptError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errExternalCredentialWaitCancelled):
		writeExternalCredentialWaitCancelled(w)
	case errors.Is(err, cpa.ErrExternalRejectionUnavailable),
		errors.Is(err, freshkeyapply.ErrExternalUnavailable),
		errors.Is(err, freshkeyapply.ErrUnavailable):
		writeExternalAuthorityUnavailable(w)
	case errors.Is(err, cpa.ErrExternalTargetMoved):
		writeExternalAdoptCode(w, http.StatusConflict, "external_target_moved")
	case errors.Is(err, cpa.ErrManagementClientForbidden):
		writeExternalManagementForbidden(w)
	case errors.Is(err, cpa.ErrManagementRejected):
		writeExternalManagementRejected(w)
	case errors.Is(err, repoErrConflict):
		writeSecretOperationConflict(w)
	case errors.Is(err, freshkeyapply.ErrGeneration):
		writeExternalAdoptCode(w, http.StatusConflict, "key_operation_generation_mismatch")
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// repoErrConflict is the repository conflict sentinel: a journaled operation is
// still in flight, so an adopt refuses with the same 409 shape as a key write.
var repoErrConflict = repo.ErrConflict

func writeExternalAdoptCode(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeFreshJSON(w, struct {
		Code string `json:"code"`
	}{code})
}

// decodeEmptyJSONObject enforces the shared strict-empty-object contract:
// application/json content type, a 128-byte body bound, no unknown fields, and
// exactly one JSON object with no trailing tokens.
func decodeEmptyJSONObject(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Content-Type") != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return false
	}
	var body *struct{}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
	d.DisallowUnknownFields()
	var trailing any
	if d.Decode(&body) != nil || body == nil || d.Decode(&trailing) != io.EOF {
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	return true
}

// isAdoptExternalResource identifies the one-click adopt endpoint.
func isAdoptExternalResource(resource string) bool {
	return resource == "api-keys/adopt-external"
}

// precheckExternalGate is the host-specific saved-credential precheck. It runs
// before decode-free local gating and returns the refreshed committed generation
// when the host has one (Upgrade) or 0 when it does not (Fresh).
type precheckExternalGate func(ctx context.Context) (uint64, error)

// serveAdoptExternalKeys is the host-agnostic implementation of
// POST api-keys/adopt-external. Both the Fresh application and the Upgrade key
// workspace route here, so the auth/content-type/method/external-gate table and
// response shape are identical across the two runtime hosts.
func serveAdoptExternalKeys(
	w http.ResponseWriter,
	r *http.Request,
	authority *freshkeyapply.Service,
	isExternal bool,
	generation uint64,
	precheck precheckExternalGate,
	withGate func(context.Context) context.Context,
	newAdminMatcher func(context.Context, *http.Request) func(string) (bool, error),
	wakeProjection func(),
) {
	// The method gate runs first in every mode so a non-POST always answers
	// 405 Allow: POST whether or not the installation is External.
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !isExternal || authority == nil || !authority.KeyOperationsEnabled() {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if !decodeEmptyJSONObject(w, r) {
		return
	}
	if precheck != nil {
		preGen, preErr := precheck(r.Context())
		if preErr != nil {
			writeExternalAdoptError(w, preErr)
			return
		}
		if preGen != 0 {
			generation = preGen
		}
	}
	adoptCtx := r.Context()
	if withGate != nil {
		adoptCtx = withGate(adoptCtx)
	}
	var adminMatcher func(string) (bool, error)
	if newAdminMatcher != nil {
		adminMatcher = newAdminMatcher(r.Context(), r)
	}
	result, err := authority.AdoptExternalKeys(adoptCtx, generation, adminMatcher)
	if err != nil {
		writeExternalAdoptError(w, err)
		return
	}
	if result.AdoptedCount > 0 && wakeProjection != nil {
		wakeProjection()
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	writeFreshJSON(w, result)
}

// freshStoreLoadTx reads the Fresh record inside the caller's transaction when
// the store offers LoadTx, otherwise it refuses the fence so the adopt rolls
// back rather than committing against an unreadable target.
func freshStoreLoadTx(ctx context.Context, tx *sql.Tx, store freshstore.Store) (freshstore.Record, error) {
	if store == nil {
		return freshstore.Record{}, freshstore.ErrNotFresh
	}
	if loader, ok := any(store).(interface {
		LoadTx(context.Context, *sql.Tx) (freshstore.Record, error)
	}); ok {
		return loader.LoadTx(ctx, tx)
	}
	return freshstore.Record{}, freshstore.ErrNotFresh
}

// freshExternalCommitFence verifies the committed External target inside the
// adopted-registration transaction for the Fresh host.
func freshExternalCommitFence(store freshstore.Store) func(ctx context.Context, tx *sql.Tx, expected freshkeyapply.ExternalInstall) error {
	return func(ctx context.Context, tx *sql.Tx, expected freshkeyapply.ExternalInstall) error {
		record, err := freshStoreLoadTx(ctx, tx, store)
		if err != nil {
			if errors.Is(err, freshstore.ErrNotFresh) {
				return freshkeyapply.ErrExternalUnavailable
			}
			return err
		}
		if !isCommittedExternalStrategy(record.Operation.Strategy) {
			return freshkeyapply.ErrExternalUnavailable
		}
		if record.Operation.Strategy.TargetIdentity != expected.Identity {
			return cpa.ErrExternalTargetMoved
		}
		if record.Operation.Strategy.TargetGeneration != expected.Checkpoint {
			return freshkeyapply.ErrGeneration
		}
		return nil
	}
}
