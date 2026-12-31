package identityprojection

import (
	"errors"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/identity"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityprojection"
)

var (
	ErrArchivedKeyMappingChanged        = errors.New("archived_key_mapping_changed")
	ErrArchivedCredentialMappingChanged = errors.New("archived_credential_mapping_changed")
	ErrArchivedProjectionMismatch       = errors.New("archived_projection_mismatch")
)

// CheckArchivedMapping verifies that an already persisted projection row is
// still compatible with the current source bindings. It is pure and never
// rewrites or repairs the archived row.
func CheckArchivedMapping(p ports.UsageIdentityProjection, keys, creds []SourceBindingRecord) error {
	if err := p.Validate(); err != nil {
		return ErrArchivedProjectionMismatch
	}
	if p.SchemaVersion != CurrentSchemaVersion {
		return ErrArchivedProjectionMismatch
	}
	if err := checkArchivedAPIKeyMapping(p, keys); err != nil {
		return err
	}
	return checkArchivedCredentialMapping(p, creds)
}

func validateBindingRecords(records []SourceBindingRecord) error {
	for _, record := range records {
		if record.CanonicalID == "" || strings.TrimSpace(record.CanonicalID) != record.CanonicalID ||
			record.RuntimeIdentity == "" || strings.TrimSpace(record.RuntimeIdentity) != record.RuntimeIdentity ||
			record.FirstSeenAtMS <= 0 ||
			(record.RetiredAtMS != 0 && record.RetiredAtMS < record.FirstSeenAtMS) {
			return ErrArchivedProjectionMismatch
		}
	}
	return nil
}

func checkArchivedAPIKeyMapping(p ports.UsageIdentityProjection, keys []SourceBindingRecord) error {
	if p.APIKeySourceHash == "" {
		if p.APIKeyState != ports.StateUnknown || p.APIKeyID != nil {
			return ErrArchivedProjectionMismatch
		}
		return nil
	}
	if p.APIKeySourceHash != strings.TrimSpace(p.APIKeySourceHash) || !identity.IsValidSHA256Hex(p.APIKeySourceHash) {
		return ErrArchivedProjectionMismatch
	}
	if err := validateBindingRecords(keys); err != nil {
		return err
	}

	state, id := ResolveTemporalBinding(keys, p.EvidenceTimestampMS)
	if state == p.APIKeyState && canonicalIDsEqual(id, p.APIKeyID) {
		return nil
	}
	if state == ports.StateStale && p.APIKeyState == ports.StateUnknown && p.APIKeyID == nil && isBeforeAllBindings(keys, p.EvidenceTimestampMS) {
		return nil
	}
	return ErrArchivedKeyMappingChanged
}

func isBeforeAllBindings(keys []SourceBindingRecord, eventTimestampMS int64) bool {
	if len(keys) == 0 {
		return false
	}
	for _, key := range keys {
		if eventTimestampMS >= key.FirstSeenAtMS {
			return false
		}
	}
	return true
}

func checkArchivedCredentialMapping(p ports.UsageIdentityProjection, creds []SourceBindingRecord) error {
	if p.CredentialSourceAuthID == "" {
		if p.CredentialID != nil ||
			(p.CredentialState != ports.StateUnknown && p.CredentialState != ports.StateAmbiguous) {
			return ErrArchivedProjectionMismatch
		}
		return nil
	}
	if p.CredentialSourceAuthID != strings.TrimSpace(p.CredentialSourceAuthID) {
		return ErrArchivedProjectionMismatch
	}
	if err := validateBindingRecords(creds); err != nil {
		return err
	}

	state, id := ResolveTemporalBinding(creds, p.EvidenceTimestampMS)
	if state == p.CredentialState && canonicalIDsEqual(id, p.CredentialID) {
		return nil
	}
	// A credential bound strictly after an archived event was previously
	// projected as unknown; current resolution yields stale (still unattributed).
	if state == ports.StateStale && p.CredentialState == ports.StateUnknown && p.CredentialID == nil && isBeforeAllBindings(creds, p.EvidenceTimestampMS) {
		return nil
	}
	return ErrArchivedCredentialMappingChanged
}

func canonicalIDsEqual(actual, expected *string) bool {
	if actual == nil || expected == nil {
		return actual == nil && expected == nil
	}
	return *actual == *expected
}
