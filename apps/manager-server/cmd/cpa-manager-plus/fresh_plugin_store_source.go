package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshconfig"
)

const pluginStoreSourceReconcileTimeout = 5 * time.Second

func decodePluginStoreSourceToggleBody(body []byte) (bool, bool) {
	if !exactObject(body, "enabled") {
		return false, false
	}
	var payload struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Enabled == nil {
		return false, false
	}
	return *payload.Enabled, true
}

func (a *freshApplication) loadCPAMPPluginSourcePreference(ctx context.Context) bool {
	if a == nil {
		return true
	}
	if a.legacyApp != nil && a.legacyApp.Store != nil {
		if enabled, found, err := a.legacyApp.Store.LoadCPAMPPluginSourceEnabled(ctx); err == nil && found {
			return enabled
		}
		return true
	}
	if a.legacyStore != nil {
		if enabled, found, err := a.legacyStore.LoadCPAMPPluginSourceEnabled(ctx); err == nil && found {
			return enabled
		}
	}
	return true
}

func (a *freshApplication) saveCPAMPPluginSourcePreference() func(context.Context, bool) error {
	if a == nil {
		return nil
	}
	if a.legacyApp != nil && a.legacyApp.Store != nil {
		return a.legacyApp.Store.SaveCPAMPPluginSourceEnabled
	}
	if a.legacyStore != nil {
		return a.legacyStore.SaveCPAMPPluginSourceEnabled
	}
	return nil
}

func (a *freshApplication) reconcileManagedCPAMPStoreSource(ctx context.Context) {
	if a == nil || a.legacyApp == nil || a.gatewayConfig == nil {
		return
	}
	reconcileCtx, cancel := context.WithTimeout(ctx, pluginStoreSourceReconcileTimeout)
	defer cancel()
	pref := a.loadCPAMPPluginSourcePreference(reconcileCtx)
	_ = a.gatewayConfig.ReconcileManagedCPAMPStoreSource(reconcileCtx, pref)
}

// pluginStoreSource serves the canonical CPAMP Plugins Store source control:
//
//	GET plugins/store-source
//	PUT plugins/store-source   {"enabled": true|false}
//
// Managed installations reconcile and persist the operator preference. External
// installations read CPA state without silent mutation and apply explicit PUT
// changes behind the v8 version write gate.
func (a *freshApplication) pluginStoreSource(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		service := a.gatewayService(w)
		if service == nil {
			return
		}
		if a.writeExternalSavedCredentialPrecheck(w, r.Context(), func() {
			gatewayConfigReply(w, nil, cpa.ErrManagementRejected)
		}) {
			return
		}
		pref := a.loadCPAMPPluginSourcePreference(r.Context())
		status, err := service.ReadCPAMPStoreSourceStatus(a.withExternalSavedCredentialGate(r.Context()), pref)
		gatewayConfigReply(w, status, err)
	case http.MethodPut:
		body, ok := gatewayConfigBody(w, r)
		if !ok {
			return
		}
		enabled, ok := decodePluginStoreSourceToggleBody(body)
		if !ok {
			gatewayConfigReply(w, nil, freshconfig.ErrInvalid)
			return
		}
		service := a.gatewayService(w)
		if service == nil {
			return
		}
		if a.writeExternalSavedCredentialPrecheck(w, r.Context(), func() {
			gatewayConfigReply(w, nil, cpa.ErrManagementRejected)
		}) {
			return
		}
		status, err := service.SetCPAMPStoreSourceEnabled(
			a.withExternalSavedCredentialGate(r.Context()),
			enabled,
			a.saveCPAMPPluginSourcePreference(),
		)
		gatewayConfigReply(w, status, err)
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPut)
	}
}
