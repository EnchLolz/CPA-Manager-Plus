package freshconfig

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

// ReasonPluginStoreSourcePrivateUnsupported reports that the frozen private H1
// profile does not support managing the CPAMP Plugins Store source entry.
const ReasonPluginStoreSourcePrivateUnsupported = "private_profile_unsupported"

// PluginStoreSourceStatus describes the CPAMP Plugins Store source state for
// the active installation profile.
type PluginStoreSourceStatus struct {
	Mode       string `json:"mode"`
	Managed    bool   `json:"managed"`
	Editable   bool   `json:"editable"`
	Preference bool   `json:"preference"`
	Configured bool   `json:"configured"`
	SourceURL  string `json:"sourceUrl"`
	SourceName string `json:"sourceName"`
	Reason     string `json:"reason"`
}

func basePluginStoreSourceStatus(mode string) PluginStoreSourceStatus {
	return PluginStoreSourceStatus{
		Mode:       mode,
		SourceURL:  pluginstore.CPAMPStoreSourceURL,
		SourceName: pluginstore.CPAMPStoreSourceDisplayName,
	}
}

// ReconcileManagedCPAMPStoreSource reconciles CPA's plugins.store-sources
// against enabled strictly for the Managed installation profile. External,
// Private, and Unavailable profiles return nil immediately without contacting
// CPA.
func (s *Service) ReconcileManagedCPAMPStoreSource(ctx context.Context, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err := s.store.Load(ctx)
	if err != nil {
		return err
	}
	auth, err := s.resolve(ctx, r, pluginConfigScope)
	if err != nil || auth.mode != ModeManaged || auth.wire == nil {
		return nil
	}

	doc, err := auth.wire.ReadConfigDocument(ctx, auth.secret)
	if err != nil {
		return err
	}
	current := ExtractPluginStoreSources(doc)
	next, changed := pluginstore.ReconcileStoreSources(current, enabled)
	if !changed {
		return nil
	}
	done, blocked := middleware.BeginBackgroundMutation()
	if blocked {
		return nil
	}
	defer done()
	return WritePluginStoreSources(ctx, auth.wire, auth.secret, next)
}

// ReadCPAMPStoreSourceStatus returns the CPAMP Plugins Store source status for
// the active profile.
//
// In Managed mode it best-effort reconciles CPA's plugins.store-sources against
// the persisted preference before reporting status. In External mode it NEVER
// mutates external CPA configuration and only reports the observed read-only
// state.
func (s *Service) ReadCPAMPStoreSourceStatus(ctx context.Context, preference bool) (PluginStoreSourceStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err := s.store.Load(ctx)
	if err != nil {
		return PluginStoreSourceStatus{}, err
	}
	auth, resolveErr := s.resolveProfile(ctx, r)
	if errors.Is(resolveErr, cpa.ErrManagementRejected) ||
		errors.Is(resolveErr, cpa.ErrExternalTargetMoved) ||
		errors.Is(resolveErr, cpa.ErrExternalRejectionUnavailable) {
		return PluginStoreSourceStatus{}, resolveErr
	}
	if resolveErr != nil {
		if auth.mode == ModePrivate {
			status := basePluginStoreSourceStatus(ModePrivate)
			status.Reason = ReasonPluginStoreSourcePrivateUnsupported
			return status, nil
		}
		status := basePluginStoreSourceStatus(ModeUnavailable)
		status.Reason = auth.capable.Reason
		if status.Reason == "" {
			status.Reason = ReasonUnavailable
		}
		return status, nil
	}

	switch auth.mode {
	case ModeManaged:
		status := basePluginStoreSourceStatus(ModeManaged)
		status.Managed = true
		status.Editable = true
		status.Preference = preference
		if auth.wire == nil {
			status.Editable = false
			status.Reason = ReasonUnavailable
			return status, nil
		}
		doc, readErr := auth.wire.ReadConfigDocument(ctx, auth.secret)
		if readErr != nil {
			status.Editable = false
			status.Reason = ReasonReadUnavailable
			return status, nil
		}
		current := ExtractPluginStoreSources(doc)
		next, changed := pluginstore.ReconcileStoreSources(current, preference)
		if changed {
			done, blocked := middleware.BeginBackgroundMutation()
			if !blocked {
				func() {
					defer done()
					if writeErr := WritePluginStoreSources(ctx, auth.wire, auth.secret, next); writeErr == nil {
						current = next
					}
				}()
			}
		}
		status.Configured = HasConfiguredCPAMPStoreSource(current)
		return status, nil

	case ModeExternal:
		status := basePluginStoreSourceStatus(ModeExternal)
		status.Managed = false
		status.Editable = auth.capable.Writable
		if auth.wire == nil {
			status.Editable = false
			status.Reason = ReasonUnavailable
			return status, nil
		}
		if s.externalProbe == nil {
			status.Editable = false
			status.Reason = ReasonUnavailable
		} else if gateErr := s.externalWriteGate(ctx, auth); gateErr != nil {
			switch {
			case errors.Is(gateErr, cpa.ErrManagementRejected),
				errors.Is(gateErr, cpa.ErrExternalTargetMoved),
				errors.Is(gateErr, cpa.ErrExternalRejectionUnavailable):
				return PluginStoreSourceStatus{}, gateErr
			case errors.Is(gateErr, cpa.ErrExternalVersionUnsupported):
				status.Editable = false
				status.Reason = ReasonVersionUnsupported
			default:
				status.Editable = false
				status.Reason = ReasonUnavailable
			}
		}
		doc, readErr := auth.wire.ReadConfigDocument(ctx, auth.secret)
		if readErr != nil {
			if errors.Is(readErr, cpa.ErrManagementRejected) ||
				errors.Is(readErr, cpa.ErrExternalTargetMoved) ||
				errors.Is(readErr, cpa.ErrExternalRejectionUnavailable) {
				return PluginStoreSourceStatus{}, readErr
			}
			status.Editable = false
			if status.Reason != ReasonVersionUnsupported {
				status.Reason = ReasonReadUnavailable
			}
			return status, nil
		}
		configured := HasConfiguredCPAMPStoreSource(ExtractPluginStoreSources(doc))
		status.Preference = configured
		status.Configured = configured
		return status, nil

	case ModePrivate:
		status := basePluginStoreSourceStatus(ModePrivate)
		status.Reason = ReasonPluginStoreSourcePrivateUnsupported
		return status, nil

	default:
		status := basePluginStoreSourceStatus(ModeUnavailable)
		status.Reason = auth.capable.Reason
		if status.Reason == "" {
			status.Reason = ReasonUnavailable
		}
		return status, nil
	}
}

// SetCPAMPStoreSourceEnabled explicitly enables or disables the default CPAMP
// Plugins Store entry in CPA's plugins.store-sources.
//
// In Managed mode it updates CPA config and persists the managed preference via
// persistPreference. In External mode it enforces externalWriteGate (v8 version
// proof) and patches external CPA config without mutating the managed
// preference. Private mode fails closed with ErrPluginAuthority.
func (s *Service) SetCPAMPStoreSourceEnabled(
	ctx context.Context,
	enabled bool,
	persistPreference func(context.Context, bool) error,
) (PluginStoreSourceStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err := s.store.Load(ctx)
	if err != nil {
		return PluginStoreSourceStatus{}, err
	}
	auth, resolveErr := s.resolveProfile(ctx, r)
	if resolveErr != nil {
		if auth.mode == ModePrivate {
			return PluginStoreSourceStatus{}, ErrPluginAuthority
		}
		return PluginStoreSourceStatus{}, resolveErr
	}

	switch auth.mode {
	case ModeManaged:
		if auth.wire == nil {
			return PluginStoreSourceStatus{}, cpa.ErrProofUnavailable
		}
		if !auth.capable.Writable {
			return PluginStoreSourceStatus{}, ErrReadOnly
		}
		doc, err := auth.wire.ReadConfigDocument(ctx, auth.secret)
		if err != nil {
			return PluginStoreSourceStatus{}, err
		}
		current := ExtractPluginStoreSources(doc)
		next, changed := pluginstore.ReconcileStoreSources(current, enabled)
		if changed {
			if err := WritePluginStoreSources(ctx, auth.wire, auth.secret, next); err != nil {
				return PluginStoreSourceStatus{}, err
			}
		}
		if persistPreference != nil {
			if err := persistPreference(ctx, enabled); err != nil {
				return PluginStoreSourceStatus{}, err
			}
		}
		status := basePluginStoreSourceStatus(ModeManaged)
		status.Managed = true
		status.Editable = true
		status.Preference = enabled
		status.Configured = HasConfiguredCPAMPStoreSource(next)
		return status, nil

	case ModeExternal:
		if auth.wire == nil {
			return PluginStoreSourceStatus{}, cpa.ErrProofUnavailable
		}
		if err := s.externalWriteGate(ctx, auth); err != nil {
			return PluginStoreSourceStatus{}, err
		}
		if !auth.capable.Writable {
			return PluginStoreSourceStatus{}, ErrReadOnly
		}
		doc, err := auth.wire.ReadConfigDocument(ctx, auth.secret)
		if err != nil {
			return PluginStoreSourceStatus{}, err
		}
		current := ExtractPluginStoreSources(doc)
		next, changed := pluginstore.ReconcileStoreSources(current, enabled)
		if changed {
			if err := WritePluginStoreSources(ctx, auth.wire, auth.secret, next); err != nil {
				return PluginStoreSourceStatus{}, err
			}
		}
		configured := HasConfiguredCPAMPStoreSource(next)
		status := basePluginStoreSourceStatus(ModeExternal)
		status.Managed = false
		status.Editable = auth.capable.Writable
		status.Preference = configured
		status.Configured = configured
		return status, nil

	case ModePrivate:
		return PluginStoreSourceStatus{}, ErrPluginAuthority

	default:
		return PluginStoreSourceStatus{}, cpa.ErrProofUnavailable
	}
}

// PluginStoreSourceWriter is the narrow CPA configuration write surface needed
// to reconcile plugins.store-sources.
type PluginStoreSourceWriter interface {
	PatchConfigPath(ctx context.Context, management, prefix string, payload []byte) error
	DeleteConfigPath(ctx context.Context, management, path string) error
}

// ExtractPluginStoreSources extracts plugins.store-sources string entries from
// a decoded CPA configuration document.
func ExtractPluginStoreSources(doc map[string]any) []string {
	if doc == nil {
		return nil
	}
	pluginsRaw, ok := doc["plugins"]
	if !ok || pluginsRaw == nil {
		return nil
	}
	pluginsMap, ok := pluginsRaw.(map[string]any)
	if !ok {
		return nil
	}
	sourcesRaw, ok := pluginsMap["store-sources"]
	if !ok || sourcesRaw == nil {
		return nil
	}
	switch v := sourcesRaw.(type) {
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// HasConfiguredCPAMPStoreSource reports whether sources includes the canonical
// default CPAMP Plugins Store source URL.
func HasConfiguredCPAMPStoreSource(sources []string) bool {
	for _, src := range sources {
		if pluginstore.IsExactDefaultCPAMPStoreSourceURL(src) {
			return true
		}
	}
	return false
}

// WritePluginStoreSources persists the reconciled plugins.store-sources slice
// to CPA via PATCH when non-empty, or DELETE when empty (treating 404 as clean).
func WritePluginStoreSources(ctx context.Context, writer PluginStoreSourceWriter, secret string, next []string) error {
	if len(next) > 0 {
		payload, err := json.Marshal(map[string]any{"store-sources": next})
		if err != nil {
			return err
		}
		return writer.PatchConfigPath(ctx, secret, "plugins", payload)
	}
	err := writer.DeleteConfigPath(ctx, secret, "plugins.store-sources")
	if err != nil {
		var writeErr cpa.ConfigWriteError
		if errors.As(err, &writeErr) && writeErr.Status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}
