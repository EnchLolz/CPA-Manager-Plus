package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
)

const (
	pluginManagementRoutesCacheTTL     = 10 * time.Second
	pluginManagementRoutesFetchTimeout = 10 * time.Second
)

type pluginRouteCacheEntry struct {
	observation   cpa.PluginManagementRoutesObservation
	routes        map[string]struct{}
	fetchedAt     time.Time
	missRefreshed bool
}

type pluginRouteSingleflightCall struct {
	done      chan struct{}
	obs       cpa.PluginManagementRoutesObservation
	routes    map[string]struct{}
	fetchedAt time.Time
	err       error
}

type pluginRouteCache struct {
	mu             sync.Mutex
	generation     uint64
	entries        map[string]pluginRouteCacheEntry
	inflight       map[string]*pluginRouteSingleflightCall
	now            func() time.Time
	fetch          func(context.Context, string, string) (cpa.PluginManagementRoutesObservation, error)
	onJoinInflight func()
}

func (c *pluginRouteCache) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *pluginRouteCache) fetchRoutes(ctx context.Context, baseURL, managementKey string) (cpa.PluginManagementRoutesObservation, error) {
	if c != nil && c.fetch != nil {
		return c.fetch(ctx, baseURL, managementKey)
	}
	return cpa.FetchPluginManagementRoutes(ctx, baseURL, managementKey)
}

func (c *pluginRouteCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.generation++
	c.entries = nil
	clear(c.inflight)
	c.mu.Unlock()
}

func connectionFingerprint(baseURL, managementKey string) string {
	sum := sha256.Sum256([]byte(cpa.NormalizeBaseURL(baseURL) + "\x00" + strings.TrimSpace(managementKey)))
	return hex.EncodeToString(sum[:])
}

func buildPluginRouteLookupMap(routes []cpa.PluginManagementRoute) map[string]struct{} {
	if len(routes) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(routes))
	for _, rt := range routes {
		method := strings.ToUpper(strings.TrimSpace(rt.Method))
		fullPath, _, ok := cpa.NormalizePluginManagementRoutePath(rt.Path)
		if !ok || method == "" {
			continue
		}
		out[method+"\x00"+fullPath] = struct{}{}
	}
	return out
}

func isManagementAuthRejection(err error) bool {
	return errors.Is(err, cpa.ErrManagementRejected) || errors.Is(err, cpa.ErrManagementClientForbidden)
}

func (c *pluginRouteCache) waitCall(
	ctx context.Context,
	call *pluginRouteSingleflightCall,
	usedSavedKey bool,
	markAsMissRefreshed bool,
) (pluginRouteCacheEntry, error) {
	if c != nil && c.onJoinInflight != nil {
		c.onJoinInflight()
	}
	select {
	case <-call.done:
		if call.err != nil {
			if usedSavedKey && isManagementAuthRejection(call.err) {
				NoteSavedManagementKey(ctx)
			}
			return pluginRouteCacheEntry{}, call.err
		}
		return pluginRouteCacheEntry{
			observation:   call.obs,
			routes:        call.routes,
			fetchedAt:     call.fetchedAt,
			missRefreshed: markAsMissRefreshed,
		}, nil
	case <-ctx.Done():
		return pluginRouteCacheEntry{}, ctx.Err()
	}
}

func (c *pluginRouteCache) load(
	ctx context.Context,
	baseURL string,
	managementKey string,
	forceRefresh bool,
	markAsMissRefreshed bool,
) (pluginRouteCacheEntry, error) {
	fp := connectionFingerprint(baseURL, managementKey)
	now := c.currentTime()
	usedSavedKey := strings.TrimSpace(managementKey) != "" || cpa.HasExternalSavedCredentialGate(ctx)

	c.mu.Lock()
	if !forceRefresh && c.entries != nil {
		if entry, ok := c.entries[fp]; ok && now.Sub(entry.fetchedAt) < pluginManagementRoutesCacheTTL {
			c.mu.Unlock()
			return entry, nil
		}
	}
	flightKey := fp
	if forceRefresh {
		flightKey = fp + ":refresh"
	}
	if call, ok := c.inflight[flightKey]; ok {
		c.mu.Unlock()
		return c.waitCall(ctx, call, usedSavedKey, markAsMissRefreshed)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		c.mu.Unlock()
		return pluginRouteCacheEntry{}, ctxErr
	}
	startGen := c.generation
	call := &pluginRouteSingleflightCall{done: make(chan struct{})}
	if c.inflight == nil {
		c.inflight = make(map[string]*pluginRouteSingleflightCall)
	}
	c.inflight[flightKey] = call
	c.mu.Unlock()

	completed := false
	defer func() {
		if completed {
			return
		}
		c.mu.Lock()
		call.err = errors.New("plugin management route discovery aborted")
		if c.inflight[flightKey] == call {
			delete(c.inflight, flightKey)
		}
		close(call.done)
		c.mu.Unlock()
	}()

	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pluginManagementRoutesFetchTimeout)
	obs, err := c.fetchRoutes(fetchCtx, baseURL, managementKey)
	cancel()

	fetchedAt := c.currentTime()
	var routes map[string]struct{}
	if err == nil && obs.Outcome != cpa.PluginManagementRoutesError {
		routes = buildPluginRouteLookupMap(obs.Routes)
	}

	c.mu.Lock()
	call.obs = obs
	call.routes = routes
	call.fetchedAt = fetchedAt
	call.err = err
	if c.inflight[flightKey] == call {
		delete(c.inflight, flightKey)
	}
	var entry pluginRouteCacheEntry
	if err == nil && obs.Outcome != cpa.PluginManagementRoutesError {
		entry = pluginRouteCacheEntry{
			observation:   obs,
			routes:        routes,
			fetchedAt:     fetchedAt,
			missRefreshed: markAsMissRefreshed,
		}
		if c.generation == startGen {
			if c.entries == nil {
				c.entries = make(map[string]pluginRouteCacheEntry)
			}
			c.entries[fp] = entry
		}
	}
	completed = true
	close(call.done)
	c.mu.Unlock()

	if err != nil && usedSavedKey && isManagementAuthRejection(err) {
		NoteSavedManagementKey(ctx)
	}
	return entry, err
}

// InvalidatePluginManagementRoutesCache clears the cached CPA plugin
// management routes immediately after plugin or connection mutations.
func (s *Service) InvalidatePluginManagementRoutesCache() {
	if s == nil {
		return
	}
	s.pluginRoutes.invalidate()
}

func pluginManagementMethodAllowed(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		return true
	default:
		return false
	}
}

func isPluginRouteMutationRequest(method, requestPath string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return false
	}
	cleaned := strings.TrimRight(requestPath, "/")
	return cleaned == "/v0/management/plugins" ||
		strings.HasPrefix(cleaned, "/v0/management/plugins/") ||
		cleaned == "/v0/management/plugin-store" ||
		strings.HasPrefix(cleaned, "/v0/management/plugin-store/") ||
		cleaned == "/v0/management/config" ||
		cleaned == "/v0/management/config.yaml" ||
		cleaned == "/v0/management/reload" ||
		cleaned == "/v8/management/plugins" ||
		strings.HasPrefix(cleaned, "/v8/management/plugins/") ||
		cleaned == cpaV8ConfigPluginsConfigsPrefix ||
		strings.HasPrefix(cleaned, cpaV8ConfigPluginsConfigsPrefix+"/") ||
		cleaned == "/v8/management/config" ||
		cleaned == "/v8/management/config.yaml"
}

func (s *Service) admitRegisteredPluginManagementRoute(
	w http.ResponseWriter,
	r *http.Request,
	writeError func(http.ResponseWriter, int, error),
) bool {
	if !pluginManagementMethodAllowed(r.Method) {
		writeError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return false
	}
	canonicalRoutePath, _, ok := cpa.NormalizePluginManagementRoutePath(r.URL.Path)
	if !ok {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a canonical CPA plugin management path"))
		return false
	}
	setup, configured, err := s.resolveSetup(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return false
	}
	if !configured || strings.TrimSpace(setup.ManagementKey) == "" {
		writeError(w, http.StatusPreconditionRequired, errors.New("usage service is not configured"))
		return false
	}

	entry, err := s.pluginRoutes.load(r.Context(), setup.CPAUpstreamURL, setup.ManagementKey, false, false)
	if err != nil || entry.observation.Outcome == cpa.PluginManagementRoutesError {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, cpa.ErrManagementClientForbidden):
			status = http.StatusForbidden
		case errors.Is(err, cpa.ErrManagementRejected):
			status = http.StatusUnauthorized
		}
		if err == nil {
			err = errors.New("plugin management route discovery failed")
		}
		writeError(w, status, err)
		return false
	}

	if entry.observation.Outcome == cpa.PluginManagementRoutesUnsupported {
		return true
	}

	lookupKey := r.Method + "\x00" + canonicalRoutePath
	if _, matched := entry.routes[lookupKey]; matched {
		return true
	}

	if !entry.missRefreshed {
		refreshed, refreshErr := s.pluginRoutes.load(r.Context(), setup.CPAUpstreamURL, setup.ManagementKey, true, true)
		if refreshErr != nil || refreshed.observation.Outcome == cpa.PluginManagementRoutesError {
			status := http.StatusBadGateway
			switch {
			case errors.Is(refreshErr, cpa.ErrManagementClientForbidden):
				status = http.StatusForbidden
			case errors.Is(refreshErr, cpa.ErrManagementRejected):
				status = http.StatusUnauthorized
			}
			if refreshErr == nil {
				refreshErr = errors.New("plugin management route discovery failed")
			}
			writeError(w, status, refreshErr)
			return false
		}
		if refreshed.observation.Outcome == cpa.PluginManagementRoutesUnsupported {
			return true
		}
		if _, matched := refreshed.routes[lookupKey]; matched {
			return true
		}
	}

	writeError(w, http.StatusNotFound, errors.New("plugin management route not found"))
	return false
}
