package proxy

import (
	"errors"
	"net/http"
	"strings"
)

const (
	cpaV8ManagementPrefix = "/v8/management"

	cpaV8ConfigPath                              = "/v8/management/config"
	cpaV8ConfigYAMLPath                          = "/v8/management/config.yaml"
	cpaV8ConfigAccessAPIKeysPath                 = "/v8/management/config/access/api-keys"
	cpaV8ConfigObservabilityLogsDebugPath        = "/v8/management/config/observability/logs/debug"
	cpaV8ConfigObservabilityLogsLoggingToFile    = "/v8/management/config/observability/logs/logging-to-file"
	cpaV8ConfigObservabilityLogsRequestLog       = "/v8/management/config/observability/logs/request-log"
	cpaV8ConfigObservabilityLogsMaxTotalSizeMB   = "/v8/management/config/observability/logs/logs-max-total-size-mb"
	cpaV8ConfigObservabilityLogsErrorLogsMaxFile = "/v8/management/config/observability/logs/error-logs-max-files"
	cpaV8ConfigObservabilityUsageEnabledPath     = "/v8/management/config/observability/usage/usage-statistics-enabled"
	cpaV8ConfigRequestsProxyURLPath              = "/v8/management/config/requests/proxy-url"
	cpaV8ConfigRoutingRetryPath                  = "/v8/management/config/routing/retry/request-retry"
	cpaV8ConfigRoutingForceModelPrefixPath       = "/v8/management/config/routing/force-model-prefix"
	cpaV8ConfigRoutingStrategyPath               = "/v8/management/config/routing/strategy"
	cpaV8ConfigOAuthAIStudioWSAuthPath           = "/v8/management/config/oauth/providers/aistudio/ws-auth"
	cpaV8ConfigOAuthExcludedModelsPath           = "/v8/management/config/oauth/excluded-models"
	cpaV8ConfigOAuthModelAliasPath               = "/v8/management/config/oauth/model-alias"
	cpaV8ConfigPluginsConfigsPrefix              = "/v8/management/config/plugins/configs"

	cpaV8CredentialsStatusPath   = "/v8/management/credentials/status"
	cpaV8CredentialsFieldsPath   = "/v8/management/credentials/fields"
	cpaV8CredentialsDownloadPath = "/v8/management/credentials/download"
	cpaV8CredentialsModelsPath   = "/v8/management/credentials/models"
	cpaV8CredentialsRefreshPath  = "/v8/management/credentials/refresh"

	cpaV8RoutingModelDefinitionsPrefix = "/v8/management/routing/model-definitions"
	cpaV8RoutingCooldownResetPath      = "/v8/management/routing/cooldown/reset"

	cpaV8OAuthAuthURLPath = "/v8/management/oauth/auth-url"
	cpaV8OAuthImportPath  = "/v8/management/oauth/import"

	cpaV8ObservabilityLogsPath           = "/v8/management/observability/logs"
	cpaV8ObservabilityLogsErrorsPath     = "/v8/management/observability/logs/errors"
	cpaV8ObservabilityLogsRequestsPrefix = "/v8/management/observability/logs/requests"
	cpaV8ObservabilityUsageAPIKeysPath   = "/v8/management/observability/usage/api-keys"

	cpaV8PluginsStorePath        = "/v8/management/plugins/store"
	cpaV8ServerLatestVersionPath = "/v8/management/server/latest-version"
	cpaV8RequestsAPICallPath     = "/v8/management/requests/api-call"
)

func isCPAV8ManagementSubtree(requestPath string) bool {
	return requestPath == cpaV8ManagementPrefix || strings.HasPrefix(requestPath, cpaV8ManagementPrefix+"/")
}

// isUncompressedV8ConfigReadPath reports whether requestPath is one of the three
// raw config document routes whose response body CPAMP parses directly, so the
// outbound request must forbid upstream compression.
func isUncompressedV8ConfigReadPath(requestPath string) bool {
	return requestPath == cpaV8ConfigPath ||
		requestPath == cpaV8ConfigYAMLPath ||
		requestPath == cpaV8ConfigAccessAPIKeysPath
}

// isCanonicalV8DynamicSegment mirrors apps/web/src/panel/managementTarget.ts
// segment bounds (rejecting leading dots and >256-byte segments) while
// remaining subordinate to canonical_path.go's strict raw-vs-clean wire-path
// security contract (no percent-encoded bytes such as log%201).
func isCanonicalV8DynamicSegment(segment string) bool {
	if segment == "" || len(segment) > 256 || strings.HasPrefix(segment, ".") || strings.Contains(segment, "..") {
		return false
	}
	if strings.ContainsAny(segment, "/\\#?%:*;") {
		return false
	}
	for i := range len(segment) {
		b := segment[i]
		isValidByte := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '-' || b == '_' || b == '.'
		if !isValidByte {
			return false
		}
	}
	return true
}

func singleCanonicalV8Segment(requestPath, prefixWithSlash string) (string, bool) {
	if !strings.HasPrefix(requestPath, prefixWithSlash) {
		return "", false
	}
	seg := strings.TrimPrefix(requestPath, prefixWithSlash)
	if !isCanonicalV8DynamicSegment(seg) {
		return "", false
	}
	return seg, true
}

func lookupCPAV8ManagementAllowedMethods(requestPath string) ([]string, bool) {
	if !isCanonicalDecodedProxyPath(requestPath) || strings.HasSuffix(requestPath, "/") {
		return nil, false
	}
	if IsCPAV8APIKeysConfigPath(requestPath) {
		if requestPath == cpaV8APIKeysConfigPath {
			return []string{http.MethodGet}, true
		}
		return []string{http.MethodGet, http.MethodPut}, true
	}
	if IsCPAV8ModelsRefreshPath(requestPath) {
		return []string{http.MethodPost}, true
	}
	if IsCPAV8CredentialsPath(requestPath) {
		return []string{http.MethodGet, http.MethodPost, http.MethodDelete}, true
	}
	if allowed := CPAV8OAuthAllowedMethod(requestPath); allowed != "" {
		return []string{allowed}, true
	}
	if IsCPAV8PluginQuotaPath(requestPath) {
		return []string{http.MethodGet, http.MethodPost}, true
	}
	if IsCPAV8PluginRoutePath(requestPath) {
		return []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodHead,
		}, true
	}

	switch requestPath {
	case cpaV8ConfigPath:
		return []string{http.MethodGet}, true
	case cpaV8ConfigYAMLPath:
		return []string{http.MethodGet, http.MethodPut}, true
	case cpaV8ConfigAccessAPIKeysPath:
		// Live V8-MIG-B uses GET and conditional whole-array PUT only; CPA v8
		// PATCH/DELETE target the whole leaf differently from v0 single-key
		// mutation, so direct proxy access admits GET and PUT only.
		return []string{http.MethodGet, http.MethodPut}, true
	case cpaV8ConfigObservabilityLogsDebugPath,
		cpaV8ConfigObservabilityLogsLoggingToFile,
		cpaV8ConfigObservabilityLogsRequestLog,
		cpaV8ConfigObservabilityLogsMaxTotalSizeMB,
		cpaV8ConfigObservabilityLogsErrorLogsMaxFile,
		cpaV8ConfigObservabilityUsageEnabledPath,
		cpaV8ConfigRoutingRetryPath,
		cpaV8ConfigRoutingForceModelPrefixPath,
		cpaV8ConfigRoutingStrategyPath,
		cpaV8ConfigOAuthAIStudioWSAuthPath:
		return []string{http.MethodGet, http.MethodPut}, true
	case cpaV8ConfigRequestsProxyURLPath:
		return []string{http.MethodGet, http.MethodPut, http.MethodDelete}, true
	case cpaV8ConfigOAuthExcludedModelsPath,
		cpaV8ConfigOAuthModelAliasPath:
		return []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, true
	case cpaV8CredentialsStatusPath,
		cpaV8CredentialsFieldsPath:
		return []string{http.MethodPatch}, true
	case cpaV8CredentialsDownloadPath,
		cpaV8CredentialsModelsPath,
		cpaV8OAuthAuthURLPath,
		cpaV8ObservabilityLogsErrorsPath,
		cpaV8ObservabilityUsageAPIKeysPath,
		cpaV8PluginsPrefix,
		cpaV8PluginsStorePath,
		cpaV8ServerLatestVersionPath:
		return []string{http.MethodGet}, true
	case cpaV8CredentialsRefreshPath,
		cpaV8RoutingCooldownResetPath,
		cpaV8OAuthImportPath,
		cpaV8RequestsAPICallPath:
		return []string{http.MethodPost}, true
	case cpaV8ObservabilityLogsPath:
		return []string{http.MethodGet, http.MethodDelete}, true
	}

	if _, ok := singleCanonicalV8Segment(requestPath, cpaV8ConfigOAuthExcludedModelsPath+"/"); ok {
		return []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, true
	}
	if _, ok := singleCanonicalV8Segment(requestPath, cpaV8ConfigOAuthModelAliasPath+"/"); ok {
		return []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, true
	}
	if id, ok := singleCanonicalV8Segment(requestPath, cpaV8ConfigPluginsConfigsPrefix+"/"); ok && isValidCPAV8PluginID(id) {
		return []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete}, true
	}
	if _, ok := singleCanonicalV8Segment(requestPath, cpaV8RoutingModelDefinitionsPrefix+"/"); ok {
		return []string{http.MethodGet}, true
	}
	if _, ok := singleCanonicalV8Segment(requestPath, cpaV8ObservabilityLogsErrorsPath+"/"); ok {
		return []string{http.MethodGet}, true
	}
	if _, ok := singleCanonicalV8Segment(requestPath, cpaV8ObservabilityLogsRequestsPrefix+"/"); ok {
		return []string{http.MethodGet}, true
	}
	// Exclude id == "store": CPA's server_management_v8.go registers static
	// GET /plugins/store alongside DELETE /plugins/:id, so /plugins/store is
	// reserved exclusively for the store listing route (GET only, 405 DELETE)
	// to prevent accidental plugin-route ambiguity.
	if id, ok := singleCanonicalV8Segment(requestPath, cpaV8PluginsPrefix+"/"); ok && id != "store" && isValidCPAV8PluginID(id) {
		return []string{http.MethodDelete}, true
	}
	const installSuffix = "/install"
	storePrefix := cpaV8PluginsStorePath + "/"
	if strings.HasPrefix(requestPath, storePrefix) && strings.HasSuffix(requestPath, installSuffix) && len(requestPath) > len(storePrefix)+len(installSuffix) {
		id := requestPath[len(storePrefix) : len(requestPath)-len(installSuffix)]
		if isValidCPAV8PluginID(id) {
			return []string{http.MethodPost}, true
		}
	}
	return nil, false
}

// IsCPAV8ManagementPath reports whether requestPath is in the explicit canonical
// CPA v8 management route allowlist.
func IsCPAV8ManagementPath(requestPath string) bool {
	_, ok := lookupCPAV8ManagementAllowedMethods(requestPath)
	return ok
}

// CPAV8ManagementMethodAllowed reports whether method is explicitly permitted on
// the canonical CPA v8 management path.
func CPAV8ManagementMethodAllowed(requestPath, method string) bool {
	allowed, ok := lookupCPAV8ManagementAllowedMethods(requestPath)
	if !ok {
		return false
	}
	for _, m := range allowed {
		if m == method {
			return true
		}
	}
	return false
}

// IsCanonicalV8ManagementRequest reports whether r targets an explicitly
// allowed CPA v8 management route in canonical URL form.
func IsCanonicalV8ManagementRequest(r *http.Request) bool {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8ManagementPath(r.URL.Path) {
		return false
	}
	if IsCPAV8PluginRoutePath(r.URL.Path) {
		return IsCanonicalV8PluginRouteRequest(r)
	}
	return true
}

// IsNonCanonicalV8ManagementRequest reports whether r is a non-canonical path
// addressing or traversing /v8/management that must be refused with 404 before
// ServeMux clean-path redirects can occur.
func IsNonCanonicalV8ManagementRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasPrefix(r.URL.Path, cpaV8ManagementPrefix+"/") && strings.HasSuffix(r.URL.Path, "/") {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8ManagementSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8ManagementSubtree(cleaned) || isCPAV8ManagementSubtree(strings.TrimSuffix(cleaned, "/"))
}

// ProxyV8Management forwards explicitly allowed canonical CPA v8 management
// routes for verified admins, enforcing exact per-route methods and full
// single-writer mutation coordination.
func (s *Service) ProxyV8Management(
	w http.ResponseWriter,
	r *http.Request,
	writeError func(http.ResponseWriter, int, error),
	methodNotAllowed func(http.ResponseWriter),
) {
	if r == nil || r.URL == nil || !IsCanonicalV8ManagementRequest(r) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy request path must be canonical"))
		return
	}
	if IsCPAV8PluginRoutePath(r.URL.Path) {
		s.ProxyV8PluginRoute(w, r, writeError, methodNotAllowed)
		return
	}
	if IsCPAV8APIKeysConfigPath(r.URL.Path) {
		s.ProxyV8APIKeysConfig(w, r, writeError, methodNotAllowed)
		return
	}
	if IsCPAV8ModelsRefreshPath(r.URL.Path) {
		s.ProxyV8ModelsRefresh(w, r, writeError, methodNotAllowed)
		return
	}
	if IsCPAV8OAuthPath(r.URL.Path) {
		s.ProxyV8OAuth(w, r, writeError, methodNotAllowed)
		return
	}
	if IsCPAV8PluginQuotaPath(r.URL.Path) {
		s.ProxyV8PluginQuota(w, r, writeError, methodNotAllowed)
		return
	}
	if !CPAV8ManagementMethodAllowed(r.URL.Path, r.Method) {
		if methodNotAllowed != nil {
			methodNotAllowed(w)
		} else {
			writeError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		}
		return
	}
	if isPluginStoreListRequest(r) {
		s.proxyPluginStoreList(w, r, writeError)
		return
	}
	proxiedReq := r
	if r.URL.Path == cpaV8ConfigPath ||
		r.URL.Path == cpaV8ConfigYAMLPath ||
		r.URL.Path == cpaV8ConfigAccessAPIKeysPath {
		proxiedReq = r.Clone(r.Context())
		proxiedReq.Header.Set("Accept-Encoding", "identity")
	}
	s.proxyToSavedSetup(w, proxiedReq, writeError, true, false)
}
