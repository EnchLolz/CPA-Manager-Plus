package cpa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// PluginManagementRoute describes one CPA-registered plugin management endpoint.
type PluginManagementRoute struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Subpath string `json:"subpath,omitempty"`
}

// PluginManagementRoutesOutcome classifies CPA /v8/management/plugins route-discovery capability.
type PluginManagementRoutesOutcome string

const (
	// PluginManagementRoutesSupported means CPA v8.1.29+ returned structured management_routes metadata.
	PluginManagementRoutesSupported PluginManagementRoutesOutcome = "supported"
	// PluginManagementRoutesUnsupported means CPA returned 404/405/410 or omitted management_routes (< v8.1.29).
	PluginManagementRoutesUnsupported PluginManagementRoutesOutcome = "unsupported"
	// PluginManagementRoutesError means route discovery failed with auth/transport/upstream error (fail closed).
	PluginManagementRoutesError PluginManagementRoutesOutcome = "error"
)

// PluginManagementRoutesObservation reports the parsed CPA plugin management route surface.
type PluginManagementRoutesObservation struct {
	Outcome        PluginManagementRoutesOutcome
	PluginsEnabled bool
	Routes         []PluginManagementRoute
	StatusCode     int
}

type pluginListRouteEntry struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type pluginListEntry struct {
	ID               string                  `json:"id"`
	Registered       bool                    `json:"registered"`
	EffectiveEnabled bool                    `json:"effective_enabled"`
	Fused            *bool                   `json:"fused"`
	ManagementRoutes *[]pluginListRouteEntry `json:"management_routes"`
}

type pluginListRoutesPayload struct {
	PluginsEnabled bool               `json:"plugins_enabled"`
	Plugins        *[]pluginListEntry `json:"plugins"`
}

// NormalizePluginManagementRoutePath normalizes a plugin management route path into
// canonical "/v0/management/<subpath>" and bare "<subpath>".
func NormalizePluginManagementRoutePath(raw string) (fullPath string, subpath string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "?#;%\\ \t\r\n") {
		return "", "", false
	}
	for i := range len(trimmed) {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", "", false
		}
	}
	if strings.Contains(trimmed, "//") {
		return "", "", false
	}
	clean := strings.Trim(trimmed, "/")
	if clean == "" {
		return "", "", false
	}
	if strings.HasPrefix(clean, "v0/management/") {
		clean = strings.TrimPrefix(clean, "v0/management/")
	} else if clean == "v0/management" {
		return "", "", false
	}
	clean = strings.Trim(clean, "/")
	if clean == "" {
		return "", "", false
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, ":") || strings.Contains(seg, "*") {
			return "", "", false
		}
	}
	return "/v0/management/" + clean, clean, true
}

func normalizePluginManagementRouteMethod(raw string) (string, bool) {
	method := strings.ToUpper(strings.TrimSpace(raw))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		return method, true
	default:
		return "", false
	}
}

// FetchPluginManagementRoutes fetches GET /v8/management/plugins from CPA and extracts
// registered active plugin management_routes when supported (CPA v8.1.29+).
func FetchPluginManagementRoutes(ctx context.Context, baseURL, managementKey string) (PluginManagementRoutesObservation, error) {
	if gate := ExternalSavedCredentialGateFromContext(ctx); gate != nil {
		var obs PluginManagementRoutesObservation
		err := gate(ctx, func(requestCtx context.Context, target ExternalSavedCredentialTarget) error {
			var fetchErr error
			obs, fetchErr = fetchPluginManagementRoutesDirect(requestCtx, target.BaseURL, target.ManagementKey)
			return fetchErr
		})
		return obs, err
	}
	return fetchPluginManagementRoutesDirect(ctx, baseURL, managementKey)
}

func fetchPluginManagementRoutesDirect(ctx context.Context, baseURL, managementKey string) (PluginManagementRoutesObservation, error) {
	normalized := NormalizeBaseURL(baseURL)
	if normalized == "" {
		return PluginManagementRoutesObservation{Outcome: PluginManagementRoutesError}, errors.New("cpa base url is required")
	}
	endpoint := normalized + "/v8/management/plugins"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return PluginManagementRoutesObservation{Outcome: PluginManagementRoutesError}, err
	}
	if key := strings.TrimSpace(managementKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity, gzip")
	req.Header.Set("Cache-Control", "no-store")

	client := managementHTTPClient(ctx, 10*time.Second, true)
	res, err := client.Do(req)
	if err != nil {
		return PluginManagementRoutesObservation{Outcome: PluginManagementRoutesError}, err
	}
	defer res.Body.Close()

	ObserveExternalResponseStatus(ctx, res.StatusCode)

	switch res.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone:
		return PluginManagementRoutesObservation{
			Outcome:    PluginManagementRoutesUnsupported,
			StatusCode: res.StatusCode,
		}, nil
	case http.StatusUnauthorized:
		return PluginManagementRoutesObservation{
			Outcome:    PluginManagementRoutesError,
			StatusCode: res.StatusCode,
		}, ErrManagementRejected
	case http.StatusForbidden:
		return PluginManagementRoutesObservation{
			Outcome:    PluginManagementRoutesError,
			StatusCode: res.StatusCode,
		}, ErrManagementClientForbidden
	case http.StatusOK:
		body, ok := readBoundedJSONBody(res)
		if !ok {
			return PluginManagementRoutesObservation{
				Outcome:    PluginManagementRoutesError,
				StatusCode: res.StatusCode,
			}, errors.New("plugin management route discovery response exceeded limit or could not be read")
		}
		var payload pluginListRoutesPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			return PluginManagementRoutesObservation{
				Outcome:    PluginManagementRoutesError,
				StatusCode: res.StatusCode,
			}, fmt.Errorf("invalid plugin management route discovery payload: %w", err)
		}
		if payload.Plugins == nil {
			return PluginManagementRoutesObservation{
				Outcome:    PluginManagementRoutesError,
				StatusCode: res.StatusCode,
			}, errors.New("plugin management route discovery response omitted plugins list")
		}
		for _, entry := range *payload.Plugins {
			if entry.Registered && entry.ManagementRoutes == nil {
				return PluginManagementRoutesObservation{
					Outcome:        PluginManagementRoutesUnsupported,
					PluginsEnabled: payload.PluginsEnabled,
					StatusCode:     res.StatusCode,
				}, nil
			}
		}
		routes := make([]PluginManagementRoute, 0)
		if payload.PluginsEnabled {
			seen := make(map[string]struct{})
			for _, entry := range *payload.Plugins {
				if !entry.Registered || !entry.EffectiveEnabled || (entry.Fused != nil && *entry.Fused) || entry.ManagementRoutes == nil {
					continue
				}
				for _, route := range *entry.ManagementRoutes {
					method, methodOK := normalizePluginManagementRouteMethod(route.Method)
					fullPath, subpath, pathOK := NormalizePluginManagementRoutePath(route.Path)
					if !methodOK || !pathOK {
						continue
					}
					key := method + " " + fullPath
					if _, exists := seen[key]; exists {
						continue
					}
					seen[key] = struct{}{}
					routes = append(routes, PluginManagementRoute{
						Method:  method,
						Path:    fullPath,
						Subpath: subpath,
					})
				}
			}
		}
		return PluginManagementRoutesObservation{
			Outcome:        PluginManagementRoutesSupported,
			PluginsEnabled: payload.PluginsEnabled,
			Routes:         routes,
			StatusCode:     res.StatusCode,
		}, nil
	default:
		return PluginManagementRoutesObservation{
			Outcome:    PluginManagementRoutesError,
			StatusCode: res.StatusCode,
		}, &managementStatusError{
			what:   "plugin management route discovery failed",
			code:   res.StatusCode,
			status: res.Status,
		}
	}
}
