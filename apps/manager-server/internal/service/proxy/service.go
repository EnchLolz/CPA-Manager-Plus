package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/credentialdeletemutation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identitymutation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	identitystoreports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	quotacooldownrepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/quotacooldown"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type Service struct {
	managerConfigService           *managerconfig.Service
	store                          *store.Store
	authFileMutations              *cpaauthfiles.MutationCoordinator
	apiKeyMutations                atomic.Pointer[identitymutation.Service]
	apiKeyMutationMu               sync.Mutex
	credentialDeletes              atomic.Pointer[credentialdeletemutation.Service]
	embeddedMutationsEnabled       func(context.Context) (bool, error)
	callerAuthGuard                callerAuthGuard
	pluginRoutes                   pluginRouteCache
	pluginExtensionManifestTimeout time.Duration
	adaptedCache                   atomic.Pointer[pluginstore.AdaptedCache]
	logoCache                      atomic.Pointer[pluginstore.LogoCache]
	beforePluginStoreRead          atomic.Pointer[func(context.Context)]
}

type authFileOwnershipMutation struct {
	fileNames        []string
	ownershipTargets []model.CodexInspectionDisableOwnershipTarget
	clearAll         bool
	lockAll          bool
	statusMutation   *authFileStatusMutation
	fieldsMutation   *authFileFieldsMutation
	deleteMutation   *authFileDeleteMutation
	writeMutation    *authFileWriteMutation
}

type authFileStatusMutation struct {
	selector         string
	authIndex        string
	sourceFile       bool
	sourceIdentities []cpaauthfiles.Identity
	physicalName     string
	runtimeID        string
	provider         string
	accountID        string
	accountSnapshot  string
	hasIdentity      bool
	resolvedTarget   *cpaauthfiles.StatusMutationTarget
}

type authFileSourceIdentityPayload struct {
	Name            string          `json:"name"`
	RuntimeID       string          `json:"runtime_id"`
	AuthIndex       json.RawMessage `json:"auth_index"`
	Provider        string          `json:"provider"`
	AccountID       string          `json:"account_id"`
	AccountSnapshot string          `json:"account_snapshot"`
}

type authFileDeleteMutation struct {
	selector        string
	physicalName    string
	identities      []cpaauthfiles.Identity
	preparedTarget  cpaauthfiles.DeleteMutationTarget
	forwardSelector string
}

type authFileFieldsMutation struct {
	selector        string
	identity        cpaauthfiles.Identity
	legacy          bool
	touchesDisabled bool
}

type authFileWriteMutation struct {
	physicalName  string
	identities    []cpaauthfiles.Identity
	contentSHA256 string
}

const cpaPluginResourcePrefix = "/v0/resource/plugins"
const cpaManagementPrefix = "/v0/management"

// cpaV8APIKeysConfigPath is the CPA v8 upstream provider API-key group root
// (`api-keys`, with the eight provider families v8 loads at
// internal/config/config_v8.go:67-72). Root supports GET only; the eight
// whitelisted family subpaths support GET and PUT. Other v8 config routes
// (including the config root and `access/api-keys`) remain unreachable.
const cpaV8APIKeysConfigPath = "/v8/management/config/api-keys"
const cpaV8ModelsRefreshPath = "/v8/management/models/refresh"
const cpaV8CredentialsPath = "/v8/management/credentials"
const (
	cpaV8OAuthPrefix       = "/v8/management/oauth"
	cpaV8OAuthSIWCBindPath = "/v8/management/oauth/siwc/bind"
	cpaV8OAuthCallbackPath = "/v8/management/oauth/callback"
	cpaV8OAuthStatusPath   = "/v8/management/oauth/status"
	cpaV8OAuthSessionPath  = "/v8/management/oauth/session"
)
const cpaV8PluginsPrefix = "/v8/management/plugins"
const cpaV8PluginRoutesPrefix = "/v8/management/plugin-routes"
const codexInviteOriginHeader = "X-Codex-Invite-Origin"
const managementOriginJSONField = "management_origin"
const authFilePhysicalNameHeader = "X-CPAMP-Auth-File-Physical-Name"
const authFileDeleteIdentitiesHeader = "X-CPAMP-Auth-File-Delete-Identities"
const authFileMutationIdentityHeader = "X-CPAMP-Auth-File-Mutation-Identity"
const authFileWriteIdentitiesHeader = "X-CPAMP-Auth-File-Write-Identities"
const authFileWriteContentSHA256Header = "X-CPAMP-Auth-File-Write-Content-SHA256"

const maxAuthFileMutationRequestBytes int64 = 10*1024*1024 + 64*1024
const maxAuthFileMutationResponseBytes int64 = 1024 * 1024
const maxPluginManagementOriginBodyBytes int64 = 256 << 10
const maxV8PluginRouteBodyBytes int64 = 2 << 20
const authFileOwnershipPersistenceTimeout = 5 * time.Second
const pluginExtensionManifestTimeoutDefault = 3 * time.Second
const maxPluginExtensionManifestResponseBytes int64 = 64 * 1024

var errAuthFileMutationBodyTooLarge = errors.New("auth file mutation body is too large")
var errPluginManagementBodyTooLarge = errors.New("plugin management request body is too large")
var errPluginManifestTooLarge = errors.New("plugin extension manifest response exceeds size limit")
var errPluginManifestUnsupportedContentEncoding = errors.New("plugin extension manifest returned unsupported content encoding")

var cpaBuiltinManagementPathHeads = map[string]struct{}{
	"account-action-candidates":   {},
	"accounts":                    {},
	"ampcode":                     {},
	"api-call":                    {},
	"api-key-aliases":             {},
	"api-key-usage":               {},
	"api-keys":                    {},
	"auth-files":                  {},
	"claude-api-key":              {},
	"codex-api-key":               {},
	"codex-inspection":            {},
	"collector":                   {},
	"config":                      {},
	"config.yaml":                 {},
	"cpa-connection":              {},
	"dashboard":                   {},
	"debug":                       {},
	"error-logs-max-files":        {},
	"force-model-prefix":          {},
	"gemini-api-key":              {},
	"get-auth-status":             {},
	"interactions-api-key":        {},
	"latest-version":              {},
	"logging-to-file":             {},
	"logs":                        {},
	"logs-max-total-size-mb":      {},
	"max-retry-credentials":       {},
	"max-retry-interval":          {},
	"meta-api-key":                {},
	"model-definitions":           {},
	"model-prices":                {},
	"monitoring":                  {},
	"oauth-callback":              {},
	"oauth-excluded-models":       {},
	"oauth-model-alias":           {},
	"oauth-request-scoped-errors": {},
	"oauth-session":               {},
	"openai-compatibility":        {},
	"plugin-store":                {},
	"plugins":                     {},
	"proxy-url":                   {},
	"quota":                       {},
	"quota-exceeded":              {},
	"quota-snapshots":             {},
	"reload":                      {},
	"request-error-logs":          {},
	"request-log":                 {},
	"request-log-by-id":           {},
	"request-retry":               {},
	"reset-quota":                 {},
	"routing":                     {},
	"usage":                       {},
	"usage-queue":                 {},
	"usage-statistics-enabled":    {},
	"vertex":                      {},
	"vertex-api-key":              {},
	"ws-auth":                     {},
	"xai-api-key":                 {},
}

func New(managerConfigService *managerconfig.Service, stores ...*store.Store) *Service {
	return NewWithMutationCoordinator(managerConfigService, nil, stores...)
}

func NewWithMutationCoordinator(
	managerConfigService *managerconfig.Service,
	coordinator *cpaauthfiles.MutationCoordinator,
	stores ...*store.Store,
) *Service {
	if coordinator == nil {
		coordinator = cpaauthfiles.NewMutationCoordinator()
	}
	service := &Service{
		managerConfigService: managerConfigService,
		authFileMutations:    coordinator,
	}
	service.adaptedCache.Store(pluginstore.NewAdaptedCache())
	service.logoCache.Store(pluginstore.NewLogoCache())
	if len(stores) > 0 {
		service.store = stores[0]
	}
	return service
}

// SetAPIKeyMutationService enables Embedded-only explicit API-key identity
// handling before the HTTP server begins accepting requests.
func (s *Service) SetAPIKeyMutationService(mutations *identitymutation.Service) {
	s.apiKeyMutations.Store(mutations)
}

func (s *Service) SetCredentialDeleteService(deletes *credentialdeletemutation.Service) {
	s.credentialDeletes.Store(deletes)
}

// SetEmbeddedMutationsEnabled restricts Embedded-only API-key and credential
// mutation fences to installations that are proven Manager-owned, failing
// closed with an error when the installation strategy cannot be determined.
// Must be set before the HTTP server begins accepting requests.
func (s *Service) SetEmbeddedMutationsEnabled(enabled func(context.Context) (bool, error)) {
	s.embeddedMutationsEnabled = enabled
}

var errEmbeddedMutationFenceUnavailable = errors.New("embedded mutation fence is unavailable")

func (s *Service) resolveEmbeddedMutations(
	ctx context.Context,
	needsDeletes bool,
	needsAPIKeyMutations bool,
) (*credentialdeletemutation.Service, *identitymutation.Service, error) {
	deletes := s.credentialDeletes.Load()
	mutations := s.apiKeyMutations.Load()
	if s.embeddedMutationsEnabled == nil {
		return deletes, mutations, nil
	}
	enabled, err := s.embeddedMutationsEnabled(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !enabled {
		return nil, nil, nil
	}
	if (needsDeletes && deletes == nil) || (needsAPIKeyMutations && mutations == nil) {
		return nil, nil, errEmbeddedMutationFenceUnavailable
	}
	return deletes, mutations, nil
}

func (s *Service) ProxyManagement(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !IsCanonicalProxyRequest(r) {
		rejectNonCanonicalRequest(w, writeError, errNonCanonicalProxyRequestPath)
		return
	}
	if isCPAV8ManagementSubtree(r.URL.Path) {
		s.ProxyV8Management(w, r, writeError, func(rw http.ResponseWriter) {
			writeError(rw, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		})
		return
	}
	if IsCPAPluginManagementPath(r.URL.Path) {
		s.ProxyPluginManagement(w, r, writeError)
		return
	}
	if isPluginStoreListRequest(r) {
		s.proxyPluginStoreList(w, r, writeError)
		return
	}
	s.proxyWithSavedManagementKey(w, r, writeError)
}

func (s *Service) ProxyPluginManagement(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a CPA plugin management path"))
		return
	}
	if !s.admitRegisteredPluginManagementRoute(w, r, writeError) {
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, true)
}

func (s *Service) ProxyPluginManagementWithCallerAuth(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a CPA plugin management path"))
		return
	}
	if !pluginManagementMethodAllowed(r.Method) {
		writeError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, false, true)
}

func (s *Service) ProxyPluginResource(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !s.admitPluginResource(w, r, writeError) {
		return
	}
	s.proxyPluginResource(w, r, writeError, true)
}

func (s *Service) ProxyPluginResourceWithCallerAuth(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !s.admitPluginResource(w, r, writeError) {
		return
	}
	s.proxyPluginResource(w, r, writeError, false)
}

// admitPluginResource applies the request-side isolation policy for plugin
// resources.
//
// The method is deliberately not restricted here, and that is a statement about
// this proxy rather than about what CPA serves. CPA's plugin resource namespace
// is read-only: a pluginapi.ResourceRoute is the plugin's own page ("the
// management UI menu label for this GET resource") and the plugin host answers
// only GET, so a write forwarded from here comes back 404. A plugin that needs
// input registers a Management route, which is credentialed and unreachable from
// the sandbox - the official Codex Invite plugin posts to
// /v0/management/codex-invite/invite, not under its resource prefix.
//
// The proxy does not invent a method veto for a namespace it does not own: it
// forwards what the caller sent and lets CPA answer, which is also what the
// compatibility suite pins. Isolation does not depend on the method - the
// sandbox CSP, the response-header allowlist and the redirect confinement below
// apply to a write exactly as to a read.
//
// The caller-auth branch keeps its v1.11.11 invariant: an unauthenticated
// request is forwarded with its own (absent) authorization and never borrows the
// saved CPA management key.
func (s *Service) admitPluginResource(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) bool {
	if !IsCanonicalPluginResourceRequest(r) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be under /v0/resource/plugins/<id>"))
		return false
	}
	if !pluginResourceRequestAllowed(r) {
		writeError(w, http.StatusForbidden, errors.New("plugin resource request rejected by fetch metadata policy"))
		return false
	}
	return true
}

// proxyPluginResource proxies one admitted plugin resource request and applies
// response header normalization while confining redirects to the plugin prefix.
func (s *Service) proxyPluginResource(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), useSavedManagementKey bool) {
	if !IsCanonicalPluginResourceRequest(r) {
		rejectNonCanonicalRequest(w, writeError, errNonCanonicalProxyRequestPath)
		return
	}
	pluginPrefix := pluginResourceRequestPrefix(r.URL.Path)
	if pluginPrefix == "" {
		rejectNonCanonicalRequest(w, writeError, errors.New("plugin resource path must name one plugin"))
		return
	}
	reqForUpstream := preparePluginResourceShimRequest(r)
	s.proxyWithResponseHook(w, reqForUpstream, writeError, useSavedManagementKey, true, true, func(response *http.Response) error {
		locations := response.Header.Values("Location")
		if len(locations) > 1 || (len(locations) == 1 && !pluginResourceRedirectAllowed(locations[0], r.URL.Path, pluginPrefix)) {
			return errPluginResourceRedirectOutsidePrefix
		}
		if err := injectPluginResourceRouteShimForRequest(reqForUpstream.Method, r, response); err != nil {
			return err
		}
		applyPluginResourceResponseHeaders(response.Header)
		response.Trailer = nil
		return nil
	})
}

func (s *Service) proxyWithSavedManagementKey(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	if !IsCanonicalProxyRequest(r) || !isManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be under /v0/management/"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

// ProxyV8APIKeysConfig forwards CPA v8 upstream provider API-key group reads on
// the root and whitelisted family endpoints, plus group PUT writes on the eight
// whitelisted family endpoints only.
//
// Root /v8/management/config/api-keys accepts GET only; whitelisted family paths
// /v8/management/config/api-keys/<family> accept GET and PUT only. Disallowed
// methods on those paths return 405 Method Not Allowed, while non-whitelisted or
// non-canonical paths return 404 Not Found. Only verified CPAMP admins reach this
// proxy, and the saved CPA management key is substituted upstream.
func (s *Service) ProxyV8APIKeysConfig(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8APIKeysConfigPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be under "+cpaV8APIKeysConfigPath))
		return
	}
	if !IsCPAV8APIKeysMethodAllowed(r.URL.Path, r.Method) {
		methodNotAllowed(w)
		return
	}
	proxiedReq := r.Clone(r.Context())
	proxiedReq.Header.Set("Accept-Encoding", "identity")
	s.proxyToSavedSetup(w, proxiedReq, writeError, true, false)
}

// ProxyV8ModelsRefresh forwards an explicit CPA v8 upstream model-list refresh
// trigger (`POST /v8/management/models/refresh`) for verified admins only.
// Only canonical POST requests on that exact path are forwarded, substituting
// the saved CPA management key upstream.
func (s *Service) ProxyV8ModelsRefresh(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8ModelsRefreshPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be "+cpaV8ModelsRefreshPath))
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

// ProxyV8OAuth forwards the four exact CPA v8 OAuth SIWC management endpoints
// (`POST /v8/management/oauth/siwc/bind`, `POST /v8/management/oauth/callback`,
// `GET /v8/management/oauth/status`, `DELETE /v8/management/oauth/session`) for
// verified admins only, substituting the saved CPA management key upstream.
func (s *Service) ProxyV8OAuth(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8OAuthPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a whitelisted CPA v8 OAuth path"))
		return
	}
	allowedMethod := CPAV8OAuthAllowedMethod(r.URL.Path)
	if allowedMethod == "" || r.Method != allowedMethod {
		methodNotAllowed(w)
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

// ProxyV8PluginQuota forwards CPA v8 plugin quota reads and fetches
// (`GET /v8/management/plugins/<id>/quota` and
// `POST /v8/management/plugins/<id>/quota`) for verified admins only,
// substituting the saved CPA management key upstream without exposing sibling
// plugin management or quota reset routes.
func (s *Service) ProxyV8PluginQuota(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8PluginQuotaPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a canonical CPA v8 plugin quota path"))
		return
	}
	if !CPAV8PluginQuotaMethodAllowed(r.Method) {
		methodNotAllowed(w)
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

func (s *Service) effectivePluginExtensionManifestTimeout() time.Duration {
	if s != nil && s.pluginExtensionManifestTimeout > 0 {
		return s.pluginExtensionManifestTimeout
	}
	return pluginExtensionManifestTimeoutDefault
}

func stripUpstreamSetCookieHeaders(header http.Header) {
	if header == nil {
		return
	}
	deleteProxyHeaderCaseInsensitive(header, "Set-Cookie")
	deleteProxyHeaderCaseInsensitive(header, "Set-Cookie2")
}

// ProxyV8PluginRoute forwards CPA v8 scoped plugin management routes
// (`/v8/management/plugin-routes/:id/*subpath`) for verified admins only,
// substituting the saved CPA management key upstream.
func (s *Service) ProxyV8PluginRoute(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !IsCPAV8PluginRoutePath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("proxy path must be a canonical CPA v8 plugin route path"))
		return
	}
	if !CPAV8PluginRouteMethodAllowed(r.Method) {
		methodNotAllowed(w)
		return
	}
	isManifestGet := r.Method == http.MethodGet && IsCPAV8PluginExtensionManifestPath(r.URL.Path)
	proxiedReq := r
	if isManifestGet {
		manifestCtx, cancel := context.WithTimeout(r.Context(), s.effectivePluginExtensionManifestTimeout())
		defer cancel()
		proxiedReq = r.WithContext(manifestCtx)
	}
	s.proxyWithResponseHook(w, proxiedReq, writeError, true, true, false, func(response *http.Response) error {
		stripUpstreamSetCookieHeaders(response.Header)
		if !isManifestGet {
			return nil
		}
		if hasUnsupportedContentEncoding(response.Header) {
			if response.Body != nil {
				_ = response.Body.Close()
			}
			return errPluginManifestUnsupportedContentEncoding
		}
		if response.ContentLength > maxPluginExtensionManifestResponseBytes {
			if response.Body != nil {
				_ = response.Body.Close()
			}
			return errPluginManifestTooLarge
		}
		if response.Body != nil && response.Body != http.NoBody {
			body, err := io.ReadAll(io.LimitReader(response.Body, maxPluginExtensionManifestResponseBytes+1))
			if err != nil {
				_ = response.Body.Close()
				return err
			}
			if int64(len(body)) > maxPluginExtensionManifestResponseBytes {
				_ = response.Body.Close()
				return errPluginManifestTooLarge
			}
			if closeErr := response.Body.Close(); closeErr != nil {
				return closeErr
			}
			response.Body = io.NopCloser(bytes.NewReader(body))
			response.ContentLength = int64(len(body))
			response.TransferEncoding = nil
			deleteProxyHeaderCaseInsensitive(response.Header, "Transfer-Encoding")
			if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusNotModified {
				deleteProxyHeaderCaseInsensitive(response.Header, "Content-Length")
				response.Header.Set("Content-Length", strconv.Itoa(len(body)))
			} else {
				deleteProxyHeaderCaseInsensitive(response.Header, "Content-Length")
			}
		}
		return nil
	})
}
func (s *Service) proxyToSavedSetup(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), useSavedManagementKey bool, rewritePluginOrigin bool) {
	if !IsCanonicalProxyRequest(r) || IsNonCanonicalProxyNamespaceRequest(r) || IsCPAPluginResourcePath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errNonCanonicalProxyRequestPath)
		return
	}
	s.proxyWithResponseHook(w, r, writeError, useSavedManagementKey, rewritePluginOrigin, false, nil)
}

// proxyWithResponseHook is proxyToSavedSetup with an extra response-rewrite
// step. The hook runs before the ownership bookkeeping so a rejected response
// cannot be mistaken for a successful mutation.
func (s *Service) proxyWithResponseHook(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), useSavedManagementKey bool, rewritePluginOrigin bool, isPluginResource bool, rewriteResponse func(*http.Response) error) {
	if !IsCanonicalProxyRequest(r) || IsNonCanonicalProxyNamespaceRequest(r) || isPluginResource != IsCPAPluginResourcePath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errNonCanonicalProxyRequestPath)
		return
	}
	setup, ok, err := s.resolveSetup(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok || (useSavedManagementKey && strings.TrimSpace(setup.ManagementKey) == "") {
		writeError(w, http.StatusPreconditionRequired, errors.New("usage service is not configured"))
		return
	}
	target, err := url.Parse(setup.CPAUpstreamURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if rewritePluginOrigin {
		var bodyErr error
		if isPluginResource || (r.URL != nil && IsCPAPluginResourcePath(r.URL.Path)) {
			if r != nil && hasUnsupportedPluginContentEncoding(r.Header) {
				bodyErr = errUnsupportedPluginContentEncoding
			} else {
				bodyErr = enforcePluginResourceBodyLimit(r)
			}
		} else if !useSavedManagementKey {
			if r != nil && hasUnsupportedPluginContentEncoding(r.Header) {
				bodyErr = errUnsupportedPluginContentEncoding
			} else {
				bodyErr = enforcePluginResourceBodyLimit(r)
				if bodyErr == nil {
					bodyErr = rewritePluginManagementOriginBody(r, target)
				}
			}
		} else {
			bodyLimit := maxPluginManagementOriginBodyBytes
			if r.URL != nil && IsCPAV8PluginRoutePath(r.URL.Path) {
				bodyLimit = maxV8PluginRouteBodyBytes
			}
			bodyErr = rewritePluginManagementOriginBodyWithLimit(r, target, bodyLimit)
		}
		if bodyErr != nil {
			closeUnreadProxyBody(w, r)
			status := http.StatusBadRequest
			if errors.Is(bodyErr, errPluginManagementBodyTooLarge) {
				status = http.StatusRequestEntityTooLarge
			} else if errors.Is(bodyErr, errUnsupportedPluginContentEncoding) {
				status = http.StatusUnsupportedMediaType
			}
			writeError(w, status, bodyErr)
			return
		}
	}
	var (
		ownershipMutation       authFileOwnershipMutation
		releaseAuthFileMutation func()
		preAcquired             bool
	)
	if existingMutation, ok := preAcquiredAuthFileMutationFromContext(r.Context()); ok {
		ownershipMutation = existingMutation
		releaseAuthFileMutation = func() {}
		preAcquired = true
	} else {
		ownershipMutation, err = inspectAuthFileOwnershipMutation(r)
		if err != nil {
			status := http.StatusBadRequest
			switch {
			case errors.Is(err, errAuthFileMutationBodyTooLarge):
				status = http.StatusRequestEntityTooLarge
			case errors.Is(err, errUnsupportedContentEncoding):
				status = http.StatusUnsupportedMediaType
			}
			closeUnreadBodyOnReject(w, r)
			writeError(w, status, err)
			return
		}
	}
	var (
		activeDeletes         *credentialdeletemutation.Service
		activeAPIKeyMutations *identitymutation.Service
	)
	needsAPIKeyMutations := isAPIKeyMutationRequest(r)
	if needsAPIKeyMutations && hasUnsupportedContentEncoding(r.Header) {
		closeUnreadBodyOnReject(w, r)
		writeError(w, http.StatusUnsupportedMediaType, errUnsupportedContentEncoding)
		return
	}
	keys, all := authFileMutationLockTargets(ownershipMutation)
	needsDeletes := ownershipMutation.deleteMutation != nil || all || len(keys) > 0
	if needsAPIKeyMutations || needsDeletes {
		var modeErr error
		activeDeletes, activeAPIKeyMutations, modeErr = s.resolveEmbeddedMutations(r.Context(), needsDeletes, needsAPIKeyMutations)
		if modeErr != nil {
			writeError(w, http.StatusServiceUnavailable, modeErr)
			return
		}
	}
	if !preAcquired {
		releaseAuthFileMutation, err = s.acquireResolvedAuthFileMutation(r.Context(), ownershipMutation, activeDeletes)
		if err != nil {
			status := http.StatusRequestTimeout
			if errors.Is(err, identitystoreports.ErrPendingCredentialDelete) {
				status = http.StatusConflict
			}
			writeError(w, status, err)
			return
		}
	}
	defer releaseAuthFileMutation()
	ownershipMutation, err = s.prepareAuthFileMutation(r.Context(), setup, r, ownershipMutation)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, cpaauthfiles.ErrStatusMutationScopeAmbiguous):
			status = http.StatusConflict
		case errors.Is(err, cpaauthfiles.ErrDeleteMutationScopeAmbiguous):
			status = http.StatusConflict
		case errors.Is(err, cpaauthfiles.ErrIdentityMismatch):
			status = http.StatusConflict
		case errors.Is(err, cpaauthfiles.ErrAuthFileNotFound):
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	revokedClaudeCooldowns, err := s.revokeClaudeCooldownOwnership(r.Context(), ownershipMutation)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	revokedOwnership, err := s.revokeInspectionOwnershipDetached(r.Context(), ownershipMutation)
	if err != nil {
		if restoreErr := s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if ownershipMutation.clearAll {
		ownershipMutation.fileNames = normalizeFileNames(append(ownershipFileNames(revokedOwnership), claudeCooldownFileNames(revokedClaudeCooldowns)...))
	}
	credentialDeleteIntentID, err := s.prepareCredentialDelete(r.Context(), activeDeletes, setup, r, ownershipMutation, revokedOwnership)
	if err != nil {
		if restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
		if restoreErr := s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
		status := http.StatusConflict
		if errors.Is(err, credentialdeletemutation.ErrRuntimeFence) {
			status = http.StatusBadGateway
		}
		writeError(w, status, err)
		return
	}
	if activeAPIKeyMutations != nil && isAPIKeyMutationRequest(r) {
		s.apiKeyMutationMu.Lock()
		defer s.apiKeyMutationMu.Unlock()
	}
	apiKeyIntentID, err := s.prepareAPIKeyMutation(r.Context(), activeAPIKeyMutations, setup, r)
	if err != nil {
		if restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
		if restoreErr := s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
		status := http.StatusConflict
		switch {
		case errors.Is(err, identitymutation.ErrRuntimeFence):
			status = http.StatusBadGateway
		case errors.Is(err, errUnsupportedContentEncoding):
			status = http.StatusUnsupportedMediaType
		}
		closeUnreadBodyOnReject(w, r)
		writeError(w, status, err)
		return
	}
	callerAuthSerialized := false
	if !useSavedManagementKey && !isPluginResource && !IsCPAPluginResourcePath(r.URL.Path) {
		callerToken := extractCallerManagementToken(r.Header)
		if !callerTokenMatchesSavedKey(callerToken, setup.ManagementKey) {
			s.callerAuthGuard.inFlightMu.Lock()
			defer s.callerAuthGuard.inFlightMu.Unlock()
			if s.callerAuthGuard.isBlocked(s.callerAuthGuard.currentTime()) {
				_ = s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership)
				_ = s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns)
				closeUnreadBodyOnReject(w, r)
				writeError(w, http.StatusTooManyRequests, errCallerAuthThrottled)
				return
			}
			callerAuthSerialized = true
		}
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	deleteOutcome := identitystoreports.CredentialDeleteUnknown
	if credentialDeleteIntentID != "" {
		baseTransport := proxy.Transport
		if baseTransport == nil {
			baseTransport = http.DefaultTransport
		}
		proxy.Transport = credentialDeleteTransport{
			base: baseTransport, deletes: activeDeletes, intentID: credentialDeleteIntentID,
			baseURL: setup.CPAUpstreamURL, managementKey: setup.ManagementKey, physicalName: ownershipMutation.deleteMutation.preparedTarget.File.Name, outcome: &deleteOutcome,
		}
	}
	if apiKeyIntentID != "" {
		baseTransport := proxy.Transport
		if baseTransport == nil {
			baseTransport = http.DefaultTransport
		}
		proxy.Transport = apiKeyMutationTransport{
			base: baseTransport, mutations: activeAPIKeyMutations, intentID: apiKeyIntentID,
			baseURL: setup.CPAUpstreamURL, managementKey: setup.ManagementKey,
		}
	}
	originalRequestPath := r.URL.Path
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		hadInviteOrigin := rewritePluginOrigin && hasNonEmptyHeaderValue(req.Header, codexInviteOriginHeader)
		sanitizeUpstreamProxyHeaders(req.Header, useSavedManagementKey)
		req.Trailer = nil
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.Host = target.Host
		if useSavedManagementKey {
			req.Header.Set("Authorization", "Bearer "+setup.ManagementKey)
			// A gate above this proxy records the refusal the CPA answers, and it
			// may only do that for a request that actually presented the saved
			// key: the caller-auth entry points forward the caller's own header.
			NoteSavedManagementKey(req.Context())
		}
		if rewritePluginOrigin {
			for k := range req.Header {
				if strings.EqualFold(k, codexInviteOriginHeader) {
					delete(req.Header, k)
				}
			}
			if hadInviteOrigin && target.Scheme != "" && target.Host != "" {
				req.Header.Set(codexInviteOriginHeader, "placeholder")
				rewriteCodexInviteOrigin(req.Header, target)
			}
		}
		if isPluginResource || rewritePluginOrigin {
			deleteProxyHeaderCaseInsensitive(req.Header, "Referer")
		}
		req.Header.Del(authFilePhysicalNameHeader)
		req.Header.Del(authFileDeleteIdentitiesHeader)
		req.Header.Del(authFileMutationIdentityHeader)
		req.Header.Del(authFileWriteIdentitiesHeader)
		req.Header.Del(authFileWriteContentSHA256Header)
		if (r.Method == http.MethodGet && IsCPAV8PluginExtensionManifestPath(originalRequestPath)) ||
			(isPluginResource && shouldPreparePluginResourceShimRequest(r)) ||
			isPluginStoreListPath(r.Method, originalRequestPath) ||
			IsCPAV8APIKeysConfigPath(originalRequestPath) || isUncompressedV8ConfigReadPath(originalRequestPath) ||
			ownershipMutation.clearAll || len(ownershipMutation.fileNames) > 0 || len(ownershipMutation.ownershipTargets) > 0 {
			// Re-assert identity encoding after sanitizeUpstreamProxyHeaders so a
			// caller cannot nominate Accept-Encoding via Connection and strip it.
			deleteProxyHeaderCaseInsensitive(req.Header, "Accept-Encoding")
			req.Header.Set("Accept-Encoding", "identity")
		}
	}
	responseProcessed := false
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		if !responseProcessed {
			if credentialDeleteIntentID == "" {
				if restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership); restoreErr != nil {
					proxyErr = fmt.Errorf("%w; restore inspection ownership: %v", proxyErr, restoreErr)
				}
			} else if deleteOutcome == identitystoreports.CredentialDeleteNotApplied {
				if restoreErr := s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns); restoreErr != nil {
					proxyErr = fmt.Errorf("%w; restore claude cooldown ownership: %v", proxyErr, restoreErr)
				}
			}
		}
		writeError(w, http.StatusBadGateway, proxyErr)
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		responseProcessed = true
		if response == nil || response.StatusCode < http.StatusOK {
			if credentialDeleteIntentID == "" && len(revokedOwnership) > 0 {
				if restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership); restoreErr != nil {
					return fmt.Errorf("%w; restore inspection ownership: %v", errUpstreamInformationalStatus, restoreErr)
				}
			}
			return errUpstreamInformationalStatus
		}
		clearResponseTrailers(response)
		if callerAuthSerialized {
			s.callerAuthGuard.recordOutcome(response.StatusCode, s.callerAuthGuard.currentTime())
		} else if !isPluginResource && !IsCPAPluginResourcePath(originalRequestPath) && !IsCPAV8PluginRoutePath(originalRequestPath) &&
			response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
			s.callerAuthGuard.reset()
		}
		if rewriteResponse != nil {
			// Plugin resource isolation runs first: a response that violates the
			// sandbox contract must fail the request before any mutation
			// bookkeeping treats it as successful.
			if err := rewriteResponse(response); err != nil {
				return err
			}
		}
		// Every proxied management or plugin response drops upstream credential
		// cookies before it reaches the browser, whichever entry point forwarded it.
		stripUpstreamSetCookieHeaders(response.Header)
		if !isPluginResource {
			stripUpstreamCORSHeaders(response.Header)
		}
		if credentialDeleteIntentID != "" {
			switch deleteOutcome {
			case identitystoreports.CredentialDeleteSuccess:
				return nil
			case identitystoreports.CredentialDeleteNotApplied:
				return s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns)
			default:
				if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
					return credentialdeletemutation.ErrOutcomeUnknown
				}
				return nil
			}
		}
		if response.StatusCode >= http.StatusMultipleChoices {
			restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership)
			// Restore Claude cooldown ownership only on definite non-5xx upstream rejections;
			// 5xx and transport failures remain fail-closed because CPA may have persisted the mutation.
			if response.StatusCode < http.StatusInternalServerError {
				restoreErr = errors.Join(restoreErr, s.restoreClaudeCooldownOwnershipDetached(r.Context(), revokedClaudeCooldowns))
			}
			return restoreErr
		}
		mutation, err := successfulAuthFileOwnershipMutation(response, ownershipMutation)
		if err != nil {
			// The upstream request may already have succeeded. Keep ownership revoked
			// when a 2xx response cannot be interpreted, otherwise a later automatic
			// recovery could overwrite the user's manual auth-file mutation.
			return err
		}
		restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), ownershipItemsNotMutated(revokedOwnership, mutation))
		// For POST uploads/replacements, CPA may write and register a credential before a
		// post-persist hook fails and reports it in a 2xx/207 "failed" list. Keep Claude claims
		// revoked on upload 2xx/207 responses; only restore unmutated non-upload items (e.g. DELETE).
		if r.Method != http.MethodPost && ownershipMutation.writeMutation == nil {
			restoreErr = errors.Join(restoreErr, s.restoreClaudeCooldownOwnershipDetached(r.Context(), claudeCooldownsNotMutated(revokedClaudeCooldowns, mutation)))
		}
		return restoreErr
	}
	proxy.ServeHTTP(newNoInformationalResponseWriter(w), stripInboundTeForReverseProxy(r))
	if isPluginRouteMutationRequest(r.Method, originalRequestPath) {
		s.InvalidatePluginManagementRoutesCache()
	}
}

func stripUpstreamCORSHeaders(header http.Header) {
	if header == nil {
		return
	}
	header.Del("Access-Control-Allow-Origin")
	header.Del("Access-Control-Allow-Methods")
	header.Del("Access-Control-Allow-Headers")
	header.Del("Access-Control-Allow-Credentials")
	header.Del("Access-Control-Max-Age")
	header.Del("Access-Control-Expose-Headers")
}

func hasNonEmptyHeaderValue(header http.Header, names ...string) bool {
	for _, name := range names {
		for _, value := range header.Values(name) {
			if strings.TrimSpace(value) != "" {
				return true
			}
		}
	}
	return false
}

func (s *Service) acquireAuthFileMutation(ctx context.Context, mutation authFileOwnershipMutation) (func(), error) {
	keys, all := authFileMutationLockTargets(mutation)
	var deletes *credentialdeletemutation.Service
	if s != nil && (mutation.deleteMutation != nil || all || len(keys) > 0) {
		var err error
		deletes, _, err = s.resolveEmbeddedMutations(ctx, true, false)
		if err != nil {
			return nil, err
		}
	}
	return s.acquireResolvedAuthFileMutation(ctx, mutation, deletes)
}

func (s *Service) acquireResolvedAuthFileMutation(
	ctx context.Context,
	mutation authFileOwnershipMutation,
	deletes *credentialdeletemutation.Service,
) (func(), error) {
	keys, all := authFileMutationLockTargets(mutation)
	if !all && len(keys) == 0 {
		return func() {}, nil
	}
	if s == nil || s.authFileMutations == nil {
		return nil, cpaauthfiles.ErrMutationCoordinatorUnavailable
	}
	var release func()
	var err error
	if all {
		release, err = s.authFileMutations.AcquireAll(ctx)
	} else {
		release, err = s.authFileMutations.Acquire(ctx, keys...)
	}
	if err != nil {
		return nil, err
	}
	if deletes != nil {
		if err := deletes.CheckOverlap(ctx, keys, all); err != nil {
			release()
			return nil, err
		}
	}
	return release, nil
}

type preAcquiredAuthFileMutationKey struct{}

func preAcquiredAuthFileMutationFromContext(ctx context.Context) (authFileOwnershipMutation, bool) {
	if ctx == nil {
		return authFileOwnershipMutation{}, false
	}
	mutation, ok := ctx.Value(preAcquiredAuthFileMutationKey{}).(authFileOwnershipMutation)
	return mutation, ok
}

// AcquireRequestAuthFileMutation parses and acquires any auth-file mutation
// lock required by r before an outer credential gate is entered, preserving the
// global lock order authFileMutations -> legacyCredentialGate.
func (s *Service) AcquireRequestAuthFileMutation(r *http.Request) (*http.Request, func(), int, error) {
	if !IsCanonicalProxyRequest(r) {
		return r, func() {}, http.StatusNotFound, errNonCanonicalProxyRequestPath
	}
	ownershipMutation, err := inspectAuthFileOwnershipMutation(r)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, errAuthFileMutationBodyTooLarge):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(err, errUnsupportedContentEncoding):
			status = http.StatusUnsupportedMediaType
		}
		return r, func() {}, status, err
	}
	keys, all := authFileMutationLockTargets(ownershipMutation)
	var deletes *credentialdeletemutation.Service
	if s != nil && (ownershipMutation.deleteMutation != nil || all || len(keys) > 0) {
		var modeErr error
		deletes, _, modeErr = s.resolveEmbeddedMutations(r.Context(), true, false)
		if modeErr != nil {
			return r, func() {}, http.StatusServiceUnavailable, modeErr
		}
	}
	release, err := s.acquireResolvedAuthFileMutation(r.Context(), ownershipMutation, deletes)
	if err != nil {
		status := http.StatusRequestTimeout
		if errors.Is(err, identitystoreports.ErrPendingCredentialDelete) {
			status = http.StatusConflict
		}
		return r, func() {}, status, err
	}
	nextCtx := context.WithValue(r.Context(), preAcquiredAuthFileMutationKey{}, ownershipMutation)
	return r.WithContext(nextCtx), release, 0, nil
}

func authFileMutationLockTargets(mutation authFileOwnershipMutation) ([]string, bool) {
	if mutation.clearAll || mutation.lockAll {
		return nil, true
	}

	names := append([]string(nil), mutation.fileNames...)
	for _, target := range mutation.ownershipTargets {
		names = append(names, target.FileName)
	}
	if mutation.statusMutation != nil {
		names = append(names, mutation.statusMutation.physicalName, mutation.statusMutation.selector)
		for _, identity := range mutation.statusMutation.sourceIdentities {
			names = append(names, identity.AuthFileName)
		}
	}
	if mutation.fieldsMutation != nil {
		names = append(names, mutation.fieldsMutation.identity.AuthFileName)
	}
	if mutation.deleteMutation != nil {
		names = append(names, mutation.deleteMutation.physicalName)
		for _, identity := range mutation.deleteMutation.identities {
			names = append(names, identity.AuthFileName)
		}
	}
	if mutation.writeMutation != nil {
		names = append(names, mutation.writeMutation.physicalName)
	}

	seen := make(map[string]struct{}, len(names))
	keys := make([]string, 0, len(names))
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, false
}

func (s *Service) prepareAuthFileMutation(
	ctx context.Context,
	setup store.Setup,
	r *http.Request,
	mutation authFileOwnershipMutation,
) (authFileOwnershipMutation, error) {
	prepared, err := s.prepareAuthFileStatusMutation(ctx, setup, r, mutation)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	prepared, err = s.prepareAuthFileFieldsMutation(ctx, setup, r, prepared)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	prepared, err = s.prepareAuthFileDeleteMutation(ctx, setup, r, prepared)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	return s.prepareAuthFileWriteMutation(ctx, setup, r, prepared)
}

func (s *Service) revokeInspectionOwnership(ctx context.Context, mutation authFileOwnershipMutation) ([]store.CodexInspectionDisableOwnership, error) {
	if s.store == nil || (!mutation.clearAll && len(mutation.fileNames) == 0 && len(mutation.ownershipTargets) == 0) {
		return nil, nil
	}
	targets := make([]model.CodexInspectionDisableOwnershipTarget, 0, len(mutation.fileNames)+len(mutation.ownershipTargets))
	for _, fileName := range mutation.fileNames {
		targets = append(targets, model.CodexInspectionDisableOwnershipTarget{FileName: fileName})
	}
	targets = append(targets, mutation.ownershipTargets...)
	return s.store.RevokeCodexInspectionDisableOwnership(ctx, targets, mutation.clearAll)
}

func (s *Service) revokeInspectionOwnershipDetached(
	ctx context.Context,
	mutation authFileOwnershipMutation,
) ([]store.CodexInspectionDisableOwnership, error) {
	persistCtx, cancel := detachedAuthFileOwnershipContext(ctx)
	defer cancel()
	return s.revokeInspectionOwnership(persistCtx, mutation)
}

type revokedClaudeCooldown struct {
	id                 int64
	fileName           string
	authIndex          string
	claimedUpdatedAtMS int64
}

// Retire ownership before forwarding an operator status change, deletion or
// replacement. The same mutation lock protects this check and the CPA write.
func (s *Service) revokeClaudeCooldownOwnership(ctx context.Context, mutation authFileOwnershipMutation) ([]revokedClaudeCooldown, error) {
	if s.store == nil || s.store.QuotaCooldowns == nil {
		return nil, nil
	}
	var fileNames []string
	var targets []model.CodexInspectionDisableOwnershipTarget
	switch {
	case mutation.statusMutation != nil:
		target := mutation.statusMutation.resolvedTarget
		if target == nil {
			return nil, nil
		}
		if target.Scope == cpaauthfiles.StatusMutationScopeSourceFile {
			fileNames = []string{target.File.Name}
		} else if target.File.Provider == "claude" {
			targets = append(targets, model.CodexInspectionDisableOwnershipTarget{FileName: target.File.Name, AuthIndex: &target.File.AuthIndex})
		}
	case mutation.fieldsMutation != nil:
		if mutation.fieldsMutation.touchesDisabled {
			targets = mutation.ownershipTargets
		}
	case mutation.writeMutation != nil:
		fileNames = []string{mutation.writeMutation.physicalName}
	default:
		fileNames, targets = mutation.fileNames, mutation.ownershipTargets
	}
	if len(fileNames) == 0 && len(targets) == 0 && !mutation.clearAll {
		return nil, nil
	}
	persistCtx, cancel := detachedAuthFileOwnershipContext(ctx)
	defer cancel()
	active, err := s.store.QuotaCooldowns.ListActive(persistCtx)
	if err != nil {
		return nil, err
	}
	var revoked []revokedClaudeCooldown
	for _, item := range active {
		if item.Owner != model.QuotaCooldownOwnerClaudeUsage429 || item.Provider != "claude" {
			continue
		}
		matched := mutation.clearAll
		for _, name := range fileNames {
			matched = matched || strings.EqualFold(strings.TrimSpace(item.AuthFileName), strings.TrimSpace(name))
		}
		for _, target := range targets {
			matched = matched || (strings.EqualFold(strings.TrimSpace(target.FileName), strings.TrimSpace(item.AuthFileName)) &&
				target.AuthIndex != nil && *target.AuthIndex == item.AuthIndex &&
				(target.Provider == nil || *target.Provider == "claude"))
		}
		if !matched {
			continue
		}
		claimedUpdatedAtMS, err := s.store.ClaimQuotaCooldownRecovery(persistCtx, item.ID, item.UpdatedAtMS, "operator changed credential status or source")
		if err != nil {
			if restoreErr := s.restoreClaudeCooldownOwnershipDetached(ctx, revoked); restoreErr != nil {
				err = errors.Join(err, restoreErr)
			}
			return nil, err
		}
		revoked = append(revoked, revokedClaudeCooldown{
			id:                 item.ID,
			fileName:           item.AuthFileName,
			authIndex:          item.AuthIndex,
			claimedUpdatedAtMS: claimedUpdatedAtMS,
		})
	}
	return revoked, nil
}

func (s *Service) restoreClaudeCooldownOwnershipDetached(ctx context.Context, items []revokedClaudeCooldown) error {
	if s.store == nil || s.store.QuotaCooldowns == nil || len(items) == 0 {
		return nil
	}
	persistCtx, cancel := detachedAuthFileOwnershipContext(ctx)
	defer cancel()
	var firstErr error
	for _, item := range items {
		if err := s.store.ReopenQuotaCooldownClaim(persistCtx, item.id, item.claimedUpdatedAtMS, ""); err != nil {
			if errors.Is(err, quotacooldownrepo.ErrConflict) || errors.Is(err, quotacooldownrepo.ErrSuperseded) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func claudeCooldownFileNames(items []revokedClaudeCooldown) []string {
	fileNames := make([]string, 0, len(items))
	for _, item := range items {
		fileNames = append(fileNames, item.fileName)
	}
	return normalizeFileNames(fileNames)
}

func claudeCooldownsNotMutated(items []revokedClaudeCooldown, mutation authFileOwnershipMutation) []revokedClaudeCooldown {
	if mutation.clearAll || len(items) == 0 {
		return nil
	}
	result := make([]revokedClaudeCooldown, 0, len(items))
	for _, item := range items {
		matched := false
		if mutation.writeMutation != nil && strings.EqualFold(strings.TrimSpace(item.fileName), strings.TrimSpace(mutation.writeMutation.physicalName)) {
			matched = true
		}
		if !matched && mutation.statusMutation != nil && mutation.statusMutation.resolvedTarget != nil {
			target := mutation.statusMutation.resolvedTarget
			if target.Scope == cpaauthfiles.StatusMutationScopeSourceFile {
				matched = strings.EqualFold(strings.TrimSpace(item.fileName), strings.TrimSpace(target.File.Name))
			} else if target.File.Provider == "claude" {
				matched = strings.EqualFold(strings.TrimSpace(item.fileName), strings.TrimSpace(target.File.Name)) &&
					target.File.AuthIndex == item.authIndex
			}
		}
		if !matched {
			for _, fileName := range mutation.fileNames {
				if strings.EqualFold(strings.TrimSpace(item.fileName), strings.TrimSpace(fileName)) {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, target := range mutation.ownershipTargets {
				if strings.EqualFold(strings.TrimSpace(target.FileName), strings.TrimSpace(item.fileName)) &&
					(target.Provider == nil || normalizeOwnershipProvider(*target.Provider) == "claude") &&
					(target.AuthIndex == nil || strings.TrimSpace(*target.AuthIndex) == "" || strings.TrimSpace(*target.AuthIndex) == item.authIndex) {
					matched = true
					break
				}
			}
		}
		if !matched {
			result = append(result, item)
		}
	}
	return result
}

func (s *Service) prepareAuthFileStatusMutation(
	ctx context.Context,
	setup store.Setup,
	r *http.Request,
	mutation authFileOwnershipMutation,
) (authFileOwnershipMutation, error) {
	if mutation.statusMutation == nil {
		return mutation, nil
	}
	client := cpaauthfiles.New(nil)
	var target cpaauthfiles.StatusMutationTarget
	var err error
	statusMutation := mutation.statusMutation
	physicalName := strings.TrimSpace(statusMutation.physicalName)
	if physicalName == "" {
		physicalName = strings.TrimSpace(statusMutation.selector)
	}
	identity := cpaauthfiles.Identity{
		AuthFileName:      physicalName,
		RuntimeID:         strings.TrimSpace(statusMutation.runtimeID),
		AuthIndex:         strings.TrimSpace(statusMutation.authIndex),
		Provider:          strings.TrimSpace(statusMutation.provider),
		AccountIDSnapshot: strings.TrimSpace(statusMutation.accountID),
		AccountSnapshot:   strings.TrimSpace(statusMutation.accountSnapshot),
	}
	if mutation.statusMutation.sourceFile {
		target, err = client.ResolveVerifiedSourceFileStatusMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			mutation.statusMutation.selector,
			mutation.statusMutation.authIndex,
			mutation.statusMutation.sourceIdentities,
		)
		if err == nil && statusMutation.hasIdentity {
			err = cpaauthfiles.VerifyResolvedIdentity(target.File, identity)
		}
	} else if statusMutation.hasIdentity {
		target, err = client.ResolveVerifiedStatusMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			identity,
		)
	} else {
		target, err = client.ResolveStatusMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			mutation.statusMutation.selector,
			mutation.statusMutation.authIndex,
		)
		if err == nil && strings.TrimSpace(statusMutation.physicalName) != "" && strings.TrimSpace(target.File.Name) != strings.TrimSpace(statusMutation.physicalName) {
			err = fmt.Errorf("%w: physical auth file %q does not match selector %q (%q)", cpaauthfiles.ErrIdentityMismatch, strings.TrimSpace(statusMutation.physicalName), mutation.statusMutation.selector, target.File.Name)
		}
	}
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	forwardSelector := target.Selector
	if trimmed := strings.TrimRight(r.URL.Path, "/"); trimmed == "/v0/management/auth-files" || trimmed == cpaV8CredentialsPath {
		forwardSelector = mutation.statusMutation.selector
	}
	if err := rewriteAuthFileStatusMutationRequest(r, target, forwardSelector); err != nil {
		return authFileOwnershipMutation{}, err
	}
	statusMutation.resolvedTarget = &target
	if target.Scope == cpaauthfiles.StatusMutationScopeSourceFile {
		mutation.fileNames = []string{target.File.Name}
		mutation.ownershipTargets = nil
		return mutation, nil
	}
	provider := target.File.Provider
	authIndex := target.File.AuthIndex
	accountID := target.File.AccountID
	accountSnapshot := target.File.AccountSnapshot
	mutation.fileNames = nil
	mutation.ownershipTargets = []model.CodexInspectionDisableOwnershipTarget{{
		FileName:        target.File.Name,
		Provider:        &provider,
		AuthIndex:       &authIndex,
		AccountID:       &accountID,
		AccountSnapshot: &accountSnapshot,
	}}
	return mutation, nil
}

func (s *Service) prepareAuthFileDeleteMutation(
	ctx context.Context,
	setup store.Setup,
	r *http.Request,
	mutation authFileOwnershipMutation,
) (authFileOwnershipMutation, error) {
	deleteMutation := mutation.deleteMutation
	if deleteMutation == nil {
		return mutation, nil
	}
	if len(deleteMutation.identities) == 0 {
		requestedSelector := strings.TrimSpace(deleteMutation.selector)
		physicalName := strings.TrimSpace(deleteMutation.physicalName)
		if requestedSelector == "" || physicalName == "" {
			return authFileOwnershipMutation{}, fmt.Errorf("%w: delete selector and physical name are required", cpaauthfiles.ErrAuthFileNotFound)
		}
		client := cpaauthfiles.New(nil)
		var (
			target cpaauthfiles.StatusMutationTarget
			err    error
		)
		if requestedSelector == physicalName {
			target, err = client.ResolveSourceFileStatusMutationTarget(ctx, setup.CPAUpstreamURL, setup.ManagementKey, physicalName, "")
		} else {
			target, err = client.ResolveStatusMutationTarget(ctx, setup.CPAUpstreamURL, setup.ManagementKey, requestedSelector, "")
			if err == nil && strings.TrimSpace(target.File.Name) != physicalName {
				return authFileOwnershipMutation{}, fmt.Errorf(
					"%w: physical auth file %q does not match selector %q (%q)",
					cpaauthfiles.ErrIdentityMismatch,
					physicalName,
					requestedSelector,
					target.File.Name,
				)
			}
		}
		if err != nil {
			return authFileOwnershipMutation{}, err
		}
		mutation.fileNames = []string{strings.TrimSpace(target.File.Name)}
		mutation.ownershipTargets = nil
		mutation.deleteMutation = nil
		return mutation, nil
	}

	target, forwardSelector, err := resolveVerifiedAuthFileDelete(ctx, setup, deleteMutation)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}

	query := r.URL.Query()
	query.Set("name", forwardSelector)
	r.URL.RawQuery = query.Encode()
	mutation.fileNames = []string{strings.TrimSpace(target.File.Name)}
	mutation.ownershipTargets = nil
	mutation.deleteMutation.preparedTarget = target
	mutation.deleteMutation.forwardSelector = forwardSelector
	return mutation, nil
}

func resolveVerifiedAuthFileDelete(ctx context.Context, setup store.Setup, mutation *authFileDeleteMutation) (cpaauthfiles.DeleteMutationTarget, string, error) {
	requestedSelector := strings.TrimSpace(mutation.selector)
	physicalName := strings.TrimSpace(mutation.physicalName)
	physicalDeleteRequested := physicalName != "" && requestedSelector == physicalName
	client := cpaauthfiles.New(nil)
	var target cpaauthfiles.DeleteMutationTarget
	var err error
	if len(mutation.identities) == 1 && !physicalDeleteRequested {
		target, err = client.ResolveVerifiedDeleteMutationTarget(ctx, setup.CPAUpstreamURL,
			setup.ManagementKey, mutation.identities[0])
	} else {
		target, err = client.ResolveVerifiedPhysicalFileDeleteTarget(ctx, setup.CPAUpstreamURL,
			setup.ManagementKey, mutation.identities)
	}
	if err != nil {
		return cpaauthfiles.DeleteMutationTarget{}, "", err
	}
	if physicalName == "" {
		physicalName = strings.TrimSpace(target.File.Name)
	}
	forwardSelector := strings.TrimSpace(target.Selector)
	if requestedSelector == physicalName {
		forwardSelector = physicalName
	} else if requestedSelector != "" && requestedSelector != forwardSelector {
		return cpaauthfiles.DeleteMutationTarget{}, "", fmt.Errorf("%w: delete selector mismatch",
			cpaauthfiles.ErrIdentityMismatch)
	}
	if forwardSelector == "" || strings.TrimSpace(target.File.Name) != physicalName {
		return cpaauthfiles.DeleteMutationTarget{}, "", cpaauthfiles.ErrDeleteMutationScopeAmbiguous
	}
	return target, forwardSelector, nil
}

func (s *Service) prepareAuthFileFieldsMutation(
	ctx context.Context,
	setup store.Setup,
	r *http.Request,
	mutation authFileOwnershipMutation,
) (authFileOwnershipMutation, error) {
	fieldsMutation := mutation.fieldsMutation
	if fieldsMutation == nil {
		return mutation, nil
	}

	client := cpaauthfiles.New(nil)
	var (
		target cpaauthfiles.StatusMutationTarget
		err    error
	)
	if fieldsMutation.legacy {
		target, err = client.ResolveStatusMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			fieldsMutation.selector,
			"",
		)
	} else {
		target, err = client.ResolveVerifiedStatusMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			fieldsMutation.identity,
		)
	}
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	if target.Scope != cpaauthfiles.StatusMutationScopeCredential {
		return authFileOwnershipMutation{}, fmt.Errorf(
			"%w: auth file fields target %q affects a physical source",
			cpaauthfiles.ErrStatusMutationScopeAmbiguous,
			strings.TrimSpace(target.File.Name),
		)
	}

	if !fieldsMutation.legacy {
		requestedSelector := strings.TrimSpace(fieldsMutation.selector)
		physicalName := strings.TrimSpace(fieldsMutation.identity.AuthFileName)
		if requestedSelector != strings.TrimSpace(target.Selector) && requestedSelector != physicalName {
			return authFileOwnershipMutation{}, fmt.Errorf(
				"%w: fields selector mismatch (expected %q or %q, got %q)",
				cpaauthfiles.ErrIdentityMismatch,
				strings.TrimSpace(target.Selector),
				physicalName,
				requestedSelector,
			)
		}
	}
	if err := rewriteAuthFileFieldsMutationRequest(r, target.Selector); err != nil {
		return authFileOwnershipMutation{}, err
	}
	if fieldsMutation.touchesDisabled {
		provider := target.File.Provider
		authIndex := target.File.AuthIndex
		accountID := target.File.AccountID
		accountSnapshot := target.File.AccountSnapshot
		mutation.fileNames = nil
		mutation.ownershipTargets = []model.CodexInspectionDisableOwnershipTarget{{
			FileName:        target.File.Name,
			Provider:        &provider,
			AuthIndex:       &authIndex,
			AccountID:       &accountID,
			AccountSnapshot: &accountSnapshot,
		}}
	} else {
		mutation.fileNames = nil
		mutation.ownershipTargets = nil
	}
	return mutation, nil
}

func (s *Service) prepareAuthFileWriteMutation(
	ctx context.Context,
	setup store.Setup,
	r *http.Request,
	mutation authFileOwnershipMutation,
) (authFileOwnershipMutation, error) {
	writeMutation := mutation.writeMutation
	if writeMutation == nil {
		return mutation, nil
	}
	if len(writeMutation.identities) == 0 {
		return authFileOwnershipMutation{}, fmt.Errorf(
			"%w: auth file write identities are required",
			cpaauthfiles.ErrAuthFileNotFound,
		)
	}

	client := cpaauthfiles.New(nil)
	target, err := client.ResolveVerifiedPhysicalFileDeleteTarget(
		ctx,
		setup.CPAUpstreamURL,
		setup.ManagementKey,
		writeMutation.identities,
	)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	physicalName := strings.TrimSpace(writeMutation.physicalName)
	if physicalName == "" || strings.TrimSpace(target.File.Name) != physicalName {
		return authFileOwnershipMutation{}, fmt.Errorf(
			"%w: auth file write target changed (expected %q, got %q)",
			cpaauthfiles.ErrIdentityMismatch,
			physicalName,
			strings.TrimSpace(target.File.Name),
		)
	}
	content, err := client.Download(ctx, setup.CPAUpstreamURL, setup.ManagementKey, physicalName)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	actualSHA256 := fmt.Sprintf("%x", sha256.Sum256(content))
	if actualSHA256 != writeMutation.contentSHA256 {
		return authFileOwnershipMutation{}, fmt.Errorf(
			"%w: auth file write content changed (expected SHA-256 %s, got %s)",
			cpaauthfiles.ErrIdentityMismatch,
			writeMutation.contentSHA256,
			actualSHA256,
		)
	}
	// Verified writes preserve inspection ownership only when the uploaded JSON
	// payload decodes cleanly and leaves every credential's disabled fingerprint
	// unchanged relative to the downloaded source content.
	if uploaded, ok := extractAuthFileWriteUploadPayload(r); ok && authFileDisabledFingerprintsMatch(content, uploaded) {
		mutation.fileNames = nil
		mutation.ownershipTargets = nil
	}
	return mutation, nil
}

func (s *Service) restoreInspectionOwnership(ctx context.Context, items []store.CodexInspectionDisableOwnership) error {
	if s.store == nil || len(items) == 0 {
		return nil
	}
	return s.store.RestoreCodexInspectionDisableOwnership(ctx, items)
}

func (s *Service) restoreInspectionOwnershipDetached(ctx context.Context, items []store.CodexInspectionDisableOwnership) error {
	persistCtx, cancel := detachedAuthFileOwnershipContext(ctx)
	defer cancel()
	return s.restoreInspectionOwnership(persistCtx, items)
}

func detachedAuthFileOwnershipContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), authFileOwnershipPersistenceTimeout)
}

func inspectAuthFileOwnershipMutation(r *http.Request) (authFileOwnershipMutation, error) {
	if !IsCanonicalProxyRequest(r) {
		return authFileOwnershipMutation{}, nil
	}
	path := strings.TrimRight(r.URL.Path, "/")
	if isGlobalAuthFileWriteRoute(r.Method, path) {
		if hasUnsupportedContentEncoding(r.Header) {
			return authFileOwnershipMutation{}, errUnsupportedContentEncoding
		}
		if r.Body != nil {
			if _, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes); err != nil {
				return authFileOwnershipMutation{}, err
			}
		}
		return authFileOwnershipMutation{lockAll: true}, nil
	}
	if path != "/v0/management/auth-files" &&
		path != "/v0/management/auth-files/status" &&
		path != "/v0/management/auth-files/fields" &&
		path != cpaV8CredentialsPath &&
		path != cpaV8CredentialsStatusPath &&
		path != cpaV8CredentialsFieldsPath {
		return authFileOwnershipMutation{}, nil
	}
	if path == "/v0/management/auth-files/fields" || path == cpaV8CredentialsFieldsPath {
		if r.Method != http.MethodPatch {
			return authFileOwnershipMutation{}, nil
		}
		if hasUnsupportedContentEncoding(r.Header) {
			return authFileOwnershipMutation{}, errUnsupportedContentEncoding
		}
		return readAuthFileFieldsMutation(r)
	}

	switch r.Method {
	case http.MethodPatch:
		if hasUnsupportedContentEncoding(r.Header) {
			return authFileOwnershipMutation{}, errUnsupportedContentEncoding
		}
		return readJSONAuthFileOwnershipMutation(r, path == "/v0/management/auth-files/status" || path == cpaV8CredentialsStatusPath)
	case http.MethodDelete:
		if hasUnsupportedContentEncoding(r.Header) {
			return authFileOwnershipMutation{}, errUnsupportedContentEncoding
		}
		queryValues, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return authFileOwnershipMutation{}, errors.New("invalid auth file query parameters")
		}
		if rawAlls, ok := queryValues["all"]; ok {
			if len(rawAlls) > 1 {
				return authFileOwnershipMutation{}, errors.New("auth file delete allows at most one all query parameter")
			}
			if len(rawAlls) == 1 {
				firstAll := rawAlls[0]
				if firstAll == "true" || firstAll == "1" || firstAll == "*" {
					return authFileOwnershipMutation{clearAll: true}, nil
				}
				if trimmed := strings.TrimSpace(firstAll); strings.EqualFold(trimmed, "true") || trimmed == "1" || trimmed == "*" {
					return authFileOwnershipMutation{}, errors.New("invalid auth file delete all query parameter")
				}
			}
		}
		identities, err := readAuthFileDeleteIdentities(r)
		if err != nil {
			return authFileOwnershipMutation{}, err
		}
		headerPhysicalNames := normalizeFileNames(r.Header.Values(authFilePhysicalNameHeader))
		if len(headerPhysicalNames) > 1 {
			return authFileOwnershipMutation{}, errors.New("auth file delete physical name must be unambiguous")
		}
		queryNames := normalizeFileNames(queryValues["name"])
		if len(headerPhysicalNames) == 1 {
			if len(queryNames) != 1 {
				return authFileOwnershipMutation{}, errors.New("physical auth file name header requires a single delete selector")
			}
			if r.Body != nil {
				raw, bodyErr := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
				if bodyErr != nil {
					return authFileOwnershipMutation{}, bodyErr
				}
				if len(bytes.TrimSpace(raw)) > 0 {
					return authFileOwnershipMutation{}, errors.New("auth file delete with physical name header must not include a request body")
				}
			}
			return authFileOwnershipMutation{
				fileNames: headerPhysicalNames,
				lockAll:   len(identities) == 0,
				deleteMutation: &authFileDeleteMutation{
					selector:     queryNames[0],
					physicalName: headerPhysicalNames[0],
					identities:   identities,
				},
			}, nil
		}
		if len(queryNames) > 0 {
			if len(identities) > 0 {
				if len(queryNames) != 1 {
					return authFileOwnershipMutation{}, errors.New("verified auth file delete requires a single unambiguous target")
				}
				if r.Body != nil {
					raw, bodyErr := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
					if bodyErr != nil {
						return authFileOwnershipMutation{}, bodyErr
					}
					if len(bytes.TrimSpace(raw)) > 0 {
						return authFileOwnershipMutation{}, errors.New("verified auth file delete must not include a request body")
					}
				}
			}
			mutation := authFileOwnershipMutation{
				fileNames: queryNames,
				lockAll:   len(identities) == 0,
			}
			if len(identities) > 0 {
				mutation.deleteMutation = &authFileDeleteMutation{
					selector:     queryNames[0],
					physicalName: queryNames[0],
					identities:   identities,
				}
			}
			return mutation, nil
		}
		if len(identities) > 0 {
			return authFileOwnershipMutation{}, errors.New("verified auth file delete requires a target")
		}
		return readJSONAuthFileOwnershipMutation(r, false)
	case http.MethodPost:
		if hasUnsupportedContentEncoding(r.Header) {
			return authFileOwnershipMutation{}, errUnsupportedContentEncoding
		}
		queryValues, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return authFileOwnershipMutation{}, errors.New("invalid auth file query parameters")
		}
		isMultipart, boundary, err := classifyAuthFileUpload(r)
		if err != nil {
			return authFileOwnershipMutation{}, err
		}
		var (
			fileNames          []string
			multipartFileCount int
		)
		if isMultipart {
			if len(queryValues["name"]) > 0 {
				return authFileOwnershipMutation{}, errors.New("multipart auth file upload does not accept name query parameter")
			}
			fileNames, multipartFileCount, err = readMultipartAuthFileNames(r, boundary)
			if err != nil {
				return authFileOwnershipMutation{}, err
			}
			if len(fileNames) == 0 {
				return authFileOwnershipMutation{}, errors.New("no files uploaded")
			}
		} else {
			if rawNames, ok := queryValues["name"]; ok {
				if len(rawNames) > 1 {
					return authFileOwnershipMutation{}, errors.New("raw auth file upload allows at most one name query parameter")
				}
				if len(rawNames) == 1 {
					name := strings.TrimSpace(rawNames[0])
					if name != "" {
						if name == "." || name == ".." || strings.ContainsAny(name, "/\\") || filepath.VolumeName(name) != "" {
							return authFileOwnershipMutation{}, errors.New("invalid auth file name")
						}
						base := filepath.Base(name)
						if !strings.HasSuffix(strings.ToLower(base), ".json") {
							return authFileOwnershipMutation{}, errors.New("invalid auth file name: .json suffix is required")
						}
						fileNames = normalizeFileNames([]string{base})
					}
				}
			}
			if r.Body != nil {
				if _, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes); err != nil {
					return authFileOwnershipMutation{}, err
				}
			}
		}
		mutation := authFileOwnershipMutation{fileNames: fileNames}
		identities, identityErr := readAuthFileIdentitiesHeader(
			r,
			authFileWriteIdentitiesHeader,
			"write",
		)
		if identityErr != nil {
			return authFileOwnershipMutation{}, identityErr
		}
		contentSHA256, contentSHA256Err := readAuthFileContentSHA256Header(r)
		if contentSHA256Err != nil {
			return authFileOwnershipMutation{}, contentSHA256Err
		}
		if len(identities) > 0 {
			if len(fileNames) != 1 || multipartFileCount > 1 {
				return authFileOwnershipMutation{}, errors.New("verified auth file write requires exactly one file")
			}
			if contentSHA256 == "" {
				return authFileOwnershipMutation{}, errors.New("verified auth file write content SHA-256 is required")
			}
			mutation.writeMutation = &authFileWriteMutation{
				physicalName:  fileNames[0],
				identities:    identities,
				contentSHA256: contentSHA256,
			}
		} else if contentSHA256 != "" {
			return authFileOwnershipMutation{}, errors.New("verified auth file write identities are required")
		}
		return mutation, nil
	default:
		return authFileOwnershipMutation{}, nil
	}
}

func readAuthFileContentSHA256Header(r *http.Request) (string, error) {
	if r == nil {
		return "", nil
	}
	raw := strings.TrimSpace(r.Header.Get(authFileWriteContentSHA256Header))
	if raw == "" {
		return "", nil
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("auth file write content SHA-256 is invalid")
	}
	return strings.ToLower(raw), nil
}

func readAuthFileDeleteIdentities(r *http.Request) ([]cpaauthfiles.Identity, error) {
	return readAuthFileIdentitiesHeader(r, authFileDeleteIdentitiesHeader, "delete")
}

func readAuthFileIdentitiesHeader(
	r *http.Request,
	headerName string,
	operation string,
) ([]cpaauthfiles.Identity, error) {
	if r == nil {
		return nil, nil
	}
	raw := strings.TrimSpace(r.Header.Get(headerName))
	if raw == "" {
		return nil, nil
	}
	decoded, err := url.QueryUnescape(raw)
	if err != nil {
		return nil, fmt.Errorf("decode auth file %s identities: %w", operation, err)
	}
	if int64(len(decoded)) > maxAuthFileMutationResponseBytes {
		return nil, errAuthFileMutationBodyTooLarge
	}
	var payload []struct {
		Name            string          `json:"name"`
		RuntimeID       string          `json:"runtimeId"`
		AuthIndex       json.RawMessage `json:"authIndex"`
		Provider        string          `json:"provider"`
		AccountID       string          `json:"accountId"`
		AccountSnapshot string          `json:"accountSnapshot"`
	}
	if err := json.Unmarshal([]byte(decoded), &payload); err != nil {
		return nil, fmt.Errorf("decode auth file %s identities: %w", operation, err)
	}
	identities := make([]cpaauthfiles.Identity, 0, len(payload))
	for _, item := range payload {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			return nil, fmt.Errorf("auth file %s identity name is required", operation)
		}
		identities = append(identities, cpaauthfiles.Identity{
			AuthFileName:      name,
			RuntimeID:         strings.TrimSpace(item.RuntimeID),
			AuthIndex:         normalizeJSONScalarString(item.AuthIndex),
			Provider:          strings.TrimSpace(item.Provider),
			AccountIDSnapshot: strings.TrimSpace(item.AccountID),
			AccountSnapshot:   strings.TrimSpace(item.AccountSnapshot),
		})
	}
	if len(identities) == 0 {
		return nil, fmt.Errorf("auth file %s identities are required", operation)
	}
	return identities, nil
}

func readAuthFileFieldsMutation(r *http.Request) (authFileOwnershipMutation, error) {
	identities, err := readAuthFileIdentitiesHeader(
		r,
		authFileMutationIdentityHeader,
		"mutation",
	)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	if len(identities) > 1 {
		return authFileOwnershipMutation{}, errors.New("auth file field mutation requires one identity")
	}
	if r.Body == nil {
		return authFileOwnershipMutation{}, errors.New("auth file fields mutation body is required")
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileFieldsRequestBytes)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	selector, touchesDisabled, err := parseStrictAuthFileFieldsPayload(raw)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	if len(identities) == 0 {
		// Legacy callers do not identify the physical file before forwarding the
		// fields mutation. Serialize it globally so a runtime selector cannot race
		// a worker that coordinates by physical file name.
		return authFileOwnershipMutation{
			lockAll: true,
			fieldsMutation: &authFileFieldsMutation{
				selector:        selector,
				legacy:          true,
				touchesDisabled: touchesDisabled,
			},
		}, nil
	}
	return authFileOwnershipMutation{
		fieldsMutation: &authFileFieldsMutation{
			selector:        selector,
			identity:        identities[0],
			touchesDisabled: touchesDisabled,
		},
	}, nil
}

func readJSONAuthFileOwnershipMutation(r *http.Request, statusPath bool) (authFileOwnershipMutation, error) {
	if r.Body == nil {
		return authFileOwnershipMutation{}, nil
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	if !isValidUTF8(raw) {
		return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return authFileOwnershipMutation{}, nil
	}
	if !statusPath && trimmed[0] == '[' {
		var arr []string
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&arr); err != nil {
			return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
		}
		if _, errEOF := dec.Token(); !errors.Is(errEOF, io.EOF) {
			return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
		}
		names := normalizeFileNames(arr)
		return authFileOwnershipMutation{
			fileNames: names,
			lockAll:   len(names) > 0,
		}, nil
	}
	if trimmed[0] != '{' {
		return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
	}
	var payload struct {
		Name                  string                          `json:"name"`
		Names                 []string                        `json:"names"`
		AuthIndex             json.RawMessage                 `json:"auth_index"`
		Disabled              json.RawMessage                 `json:"disabled"`
		CPAMPSourceFile       bool                            `json:"cpamp_source_file"`
		CPAMPPhysicalName     string                          `json:"cpamp_physical_name"`
		CPAMPRuntimeID        string                          `json:"cpamp_runtime_id"`
		CPAMPProvider         string                          `json:"cpamp_provider"`
		CPAMPAccountID        string                          `json:"cpamp_account_id"`
		CPAMPAccountSnapshot  string                          `json:"cpamp_account_snapshot"`
		CPAMPSourceIdentities []authFileSourceIdentityPayload `json:"cpamp_source_identities"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&payload); err != nil {
		return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
	}
	if _, errEOF := dec.Token(); !errors.Is(errEOF, io.EOF) {
		return authFileOwnershipMutation{}, errors.New("invalid auth file request body")
	}
	fileNames := normalizeFileNames(append(payload.Names, payload.Name))
	physicalName := strings.TrimSpace(payload.CPAMPPhysicalName)
	mutation := authFileOwnershipMutation{
		fileNames: fileNames,
		lockAll:   len(fileNames) > 0,
	}
	if statusPath || len(payload.Disabled) > 0 {
		sourceIdentities, sourceIdentityErr := normalizeAuthFileSourceIdentities(payload.CPAMPSourceIdentities)
		if sourceIdentityErr != nil {
			return authFileOwnershipMutation{}, sourceIdentityErr
		}
		if statusPath && payload.CPAMPSourceFile && len(sourceIdentities) == 0 {
			return authFileOwnershipMutation{}, errors.New("auth file source identities are required")
		}
		mutation.statusMutation = &authFileStatusMutation{
			selector:         strings.TrimSpace(payload.Name),
			authIndex:        normalizeJSONScalarString(payload.AuthIndex),
			sourceFile:       statusPath && payload.CPAMPSourceFile,
			sourceIdentities: sourceIdentities,
			physicalName:     physicalName,
			runtimeID:        strings.TrimSpace(payload.CPAMPRuntimeID),
			provider:         strings.TrimSpace(payload.CPAMPProvider),
			accountID:        strings.TrimSpace(payload.CPAMPAccountID),
			accountSnapshot:  strings.TrimSpace(payload.CPAMPAccountSnapshot),
			hasIdentity: strings.TrimSpace(payload.CPAMPProvider) != "" ||
				strings.TrimSpace(payload.CPAMPAccountID) != "" ||
				strings.TrimSpace(payload.CPAMPAccountSnapshot) != "",
		}
		if physicalName != "" || len(sourceIdentities) > 0 {
			mutation.lockAll = false
		}
	}
	return mutation, nil
}

func normalizeAuthFileSourceIdentities(payload []authFileSourceIdentityPayload) ([]cpaauthfiles.Identity, error) {
	identities := make([]cpaauthfiles.Identity, 0, len(payload))
	for _, item := range payload {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			return nil, errors.New("auth file source identity name is required")
		}
		runtimeID := strings.TrimSpace(item.RuntimeID)
		if runtimeID == "" {
			return nil, errors.New("auth file source identity runtime_id is required")
		}
		identities = append(identities, cpaauthfiles.Identity{
			AuthFileName:      name,
			RuntimeID:         runtimeID,
			AuthIndex:         normalizeJSONScalarString(item.AuthIndex),
			Provider:          strings.TrimSpace(item.Provider),
			AccountIDSnapshot: strings.TrimSpace(item.AccountID),
			AccountSnapshot:   strings.TrimSpace(item.AccountSnapshot),
		})
	}
	return identities, nil
}

func normalizeJSONScalarString(raw json.RawMessage) string {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return ""
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return strings.TrimSpace(typed.String())
	default:
		return ""
	}
}

func rewriteAuthFileStatusMutationRequest(r *http.Request, target cpaauthfiles.StatusMutationTarget, selector string) error {
	if r == nil || r.Body == nil {
		return errors.New("auth file status mutation body is required")
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return err
	}
	payload := make(map[string]json.RawMessage)
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("decode auth file status mutation: %w", err)
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		selector = target.Selector
	}
	payload["name"], _ = json.Marshal(selector)
	delete(payload, "cpamp_source_file")
	delete(payload, "cpamp_physical_name")
	delete(payload, "cpamp_runtime_id")
	delete(payload, "cpamp_provider")
	delete(payload, "cpamp_account_id")
	delete(payload, "cpamp_account_snapshot")
	delete(payload, "cpamp_source_identities")
	if authIndex := strings.TrimSpace(target.File.AuthIndex); authIndex != "" {
		payload["auth_index"], _ = json.Marshal(authIndex)
	} else {
		delete(payload, "auth_index")
	}
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode auth file status mutation: %w", err)
	}
	restoreRequestBody(r, rewritten)
	return nil
}

func rewriteAuthFileFieldsMutationRequest(r *http.Request, selector string) error {
	if r == nil || r.Body == nil {
		return errors.New("auth file fields mutation body is required")
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return err
	}
	payload := make(map[string]json.RawMessage)
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("decode auth file fields mutation: %w", err)
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return errors.New("auth file fields mutation selector is required")
	}
	payload["name"], _ = json.Marshal(selector)
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode auth file fields mutation: %w", err)
	}
	restoreRequestBody(r, rewritten)
	return nil
}

func classifyAuthFileUpload(r *http.Request) (bool, string, error) {
	if r == nil {
		return false, "", nil
	}
	contentTypes := r.Header.Values("Content-Type")
	if len(contentTypes) > 1 {
		return false, "", errors.New("multiple Content-Type headers are not allowed")
	}
	rawCT := ""
	if len(contentTypes) == 1 {
		rawCT = contentTypes[0]
	}
	ginCT := ginContentTypeToken(rawCT)
	var (
		mediaType string
		params    map[string]string
		parseErr  error
	)
	if strings.TrimSpace(rawCT) != "" {
		mediaType, params, parseErr = mime.ParseMediaType(rawCT)
	}
	lowerTrimmed := strings.ToLower(strings.TrimSpace(rawCT))
	looksMultipart := strings.EqualFold(mediaType, "multipart/form-data") ||
		strings.HasPrefix(lowerTrimmed, "multipart/") ||
		(params != nil && params["boundary"] != "") ||
		strings.Contains(strings.ToLower(rawCT), "boundary=")
	if !looksMultipart {
		return false, "", nil
	}
	if parseErr != nil || mediaType != "multipart/form-data" || ginCT != "multipart/form-data" || strings.TrimSpace(params["boundary"]) == "" {
		return false, "", errors.New("invalid multipart Content-Type header")
	}
	return true, params["boundary"], nil
}

func ginContentTypeToken(raw string) string {
	if idx := strings.IndexAny(raw, " ;"); idx >= 0 {
		return raw[:idx]
	}
	return raw
}

func readMultipartAuthFileNames(r *http.Request, boundary string) ([]string, int, error) {
	if r == nil || r.Body == nil {
		return nil, 0, nil
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return nil, 0, err
	}
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	fileNames := make([]string, 0)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		if part.FormName() == "" {
			_ = part.Close()
			continue
		}
		if rawFileName := part.FileName(); rawFileName != "" {
			trimmed := strings.TrimSpace(rawFileName)
			if trimmed == "" {
				_ = part.Close()
				return nil, 0, errors.New("invalid uploaded auth file name")
			}
			baseName := filepath.Base(trimmed)
			if baseName == "" || baseName == "." || baseName == ".." || baseName == string(filepath.Separator) {
				_ = part.Close()
				return nil, 0, errors.New("invalid uploaded auth file name")
			}
			fileNames = append(fileNames, baseName)
		}
		_ = part.Close()
	}
	return normalizeFileNames(fileNames), len(fileNames), nil
}

func successfulAuthFileOwnershipMutation(response *http.Response, mutation authFileOwnershipMutation) (authFileOwnershipMutation, error) {
	if !mutation.clearAll && len(mutation.fileNames) == 0 && len(mutation.ownershipTargets) == 0 {
		return mutation, nil
	}
	if response == nil || response.Body == nil {
		return mutation, nil
	}
	contentEncoding := strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding")))
	if contentEncoding != "" && contentEncoding != "identity" {
		return mutation, nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAuthFileMutationResponseBytes+1))
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	if int64(len(raw)) > maxAuthFileMutationResponseBytes {
		return authFileOwnershipMutation{}, errAuthFileMutationBodyTooLarge
	}
	response.Body.Close()
	response.Body = io.NopCloser(bytes.NewReader(raw))
	response.ContentLength = int64(len(raw))

	var payload struct {
		Status   string   `json:"status"`
		OK       *bool    `json:"ok"`
		Success  *bool    `json:"success"`
		Deleted  *int     `json:"deleted"`
		Uploaded *int     `json:"uploaded"`
		Files    []string `json:"files"`
		Failed   []struct {
			Name string `json:"name"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return mutation, nil
	}
	status := strings.ToLower(strings.TrimSpace(payload.Status))
	if (payload.OK != nil && !*payload.OK) ||
		(payload.Success != nil && !*payload.Success) ||
		status == "error" || status == "failed" ||
		(payload.Deleted != nil && *payload.Deleted <= 0) ||
		(payload.Uploaded != nil && *payload.Uploaded <= 0) {
		return authFileOwnershipMutation{}, nil
	}
	if fileNames := normalizeFileNames(payload.Files); len(fileNames) > 0 {
		return filterAuthFileOwnershipMutation(mutation, fileNames), nil
	}
	failed := make(map[string]struct{}, len(payload.Failed))
	for _, item := range payload.Failed {
		if fileName := strings.ToLower(strings.TrimSpace(item.Name)); fileName != "" {
			failed[fileName] = struct{}{}
		}
	}
	if len(failed) == 0 {
		if status == "ok" || status == "success" ||
			(payload.OK != nil && *payload.OK) ||
			(payload.Success != nil && *payload.Success) {
			return mutation, nil
		}
		confirmedCount := -1
		if payload.Deleted != nil {
			confirmedCount = *payload.Deleted
		}
		if payload.Uploaded != nil {
			if confirmedCount >= 0 && confirmedCount != *payload.Uploaded {
				return mutation, nil
			}
			confirmedCount = *payload.Uploaded
		}
		if confirmedCount > 0 && confirmedCount == len(normalizeFileNames(mutation.fileNames)) {
			return mutation, nil
		}
		return mutation, nil
	}
	succeeded := make([]string, 0, len(mutation.fileNames))
	for _, fileName := range mutation.fileNames {
		if _, ok := failed[strings.ToLower(strings.TrimSpace(fileName))]; !ok {
			succeeded = append(succeeded, fileName)
		}
	}
	return filterAuthFileOwnershipMutation(mutation, succeeded), nil
}

func filterAuthFileOwnershipMutation(mutation authFileOwnershipMutation, fileNames []string) authFileOwnershipMutation {
	normalizedFileNames := normalizeFileNames(fileNames)
	allowed := make(map[string]struct{}, len(normalizedFileNames))
	for _, fileName := range normalizedFileNames {
		allowed[strings.ToLower(fileName)] = struct{}{}
	}
	filteredFileNames := make([]string, 0, len(mutation.fileNames))
	for _, fileName := range mutation.fileNames {
		fileName = strings.TrimSpace(fileName)
		if _, ok := allowed[strings.ToLower(fileName)]; ok {
			filteredFileNames = append(filteredFileNames, fileName)
		}
	}
	ownershipTargets := make([]model.CodexInspectionDisableOwnershipTarget, 0, len(mutation.ownershipTargets))
	for _, target := range mutation.ownershipTargets {
		if _, ok := allowed[strings.ToLower(strings.TrimSpace(target.FileName))]; ok {
			ownershipTargets = append(ownershipTargets, target)
		}
	}
	return authFileOwnershipMutation{
		fileNames:        filteredFileNames,
		ownershipTargets: ownershipTargets,
		statusMutation:   mutation.statusMutation,
	}
}

func ownershipFileNames(items []store.CodexInspectionDisableOwnership) []string {
	fileNames := make([]string, 0, len(items))
	for _, item := range items {
		fileNames = append(fileNames, item.FileName)
	}
	return normalizeFileNames(fileNames)
}

func ownershipItemsNotMutated(items []store.CodexInspectionDisableOwnership, mutation authFileOwnershipMutation) []store.CodexInspectionDisableOwnership {
	if mutation.clearAll {
		return nil
	}
	result := make([]store.CodexInspectionDisableOwnership, 0, len(items))
	for _, item := range items {
		if !authFileOwnershipMutationMatchesItem(mutation, item) {
			result = append(result, item)
		}
	}
	return result
}

func authFileOwnershipMutationMatchesItem(mutation authFileOwnershipMutation, item store.CodexInspectionDisableOwnership) bool {
	for _, fileName := range mutation.fileNames {
		if strings.EqualFold(strings.TrimSpace(item.FileName), strings.TrimSpace(fileName)) {
			return true
		}
	}
	for _, target := range mutation.ownershipTargets {
		if ownershipTargetMatchesItem(target, item) {
			return true
		}
	}
	return false
}

func ownershipTargetMatchesItem(target model.CodexInspectionDisableOwnershipTarget, item store.CodexInspectionDisableOwnership) bool {
	if !strings.EqualFold(strings.TrimSpace(target.FileName), strings.TrimSpace(item.FileName)) {
		return false
	}
	if target.Provider != nil {
		itemProvider := strings.TrimSpace(item.Provider)
		if itemProvider != "" && normalizeOwnershipProvider(*target.Provider) != normalizeOwnershipProvider(itemProvider) {
			return false
		}
	}
	if target.AuthIndex != nil {
		authIndex := strings.TrimSpace(*target.AuthIndex)
		itemAuthIndex := strings.TrimSpace(item.AuthIndex)
		if authIndex == "" {
			if itemAuthIndex != "" {
				return false
			}
		} else if itemAuthIndex != "" && itemAuthIndex != authIndex {
			return false
		}
	}
	if target.AccountID != nil {
		accountID := strings.TrimSpace(*target.AccountID)
		itemAccountID := strings.TrimSpace(item.AccountID)
		if accountID == "" {
			if itemAccountID != "" {
				return false
			}
		} else if itemAccountID != "" {
			if itemAccountID != accountID {
				return false
			}
		} else if itemAccountSnapshot := strings.TrimSpace(item.AccountSnapshot); itemAccountSnapshot != "" {
			if target.AccountSnapshot == nil || strings.TrimSpace(*target.AccountSnapshot) != itemAccountSnapshot {
				return false
			}
		}
	}
	if (target.AccountID == nil || strings.TrimSpace(*target.AccountID) == "") && target.AccountSnapshot != nil {
		accountSnapshot := strings.TrimSpace(*target.AccountSnapshot)
		itemAccountSnapshot := strings.TrimSpace(item.AccountSnapshot)
		if accountSnapshot == "" {
			if itemAccountSnapshot != "" {
				return false
			}
		} else if itemAccountSnapshot != "" && itemAccountSnapshot != accountSnapshot {
			return false
		}
	}
	return true
}

func normalizeOwnershipProvider(value string) string {
	provider := strings.ToLower(strings.TrimSpace(value))
	provider = strings.ReplaceAll(provider, "_", "-")
	switch provider {
	case "", "codex":
		return "codex"
	case "x-ai", "grok":
		return "xai"
	default:
		return provider
	}
}

func readAndRestoreRequestBody(r *http.Request, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errAuthFileMutationBodyTooLarge
	}
	if errClose := r.Body.Close(); errClose != nil {
		return nil, errClose
	}
	restoreRequestBody(r, raw)
	r.Trailer = nil
	r.TransferEncoding = nil
	return raw, nil
}

func normalizeFileNames(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		fileName := strings.TrimSpace(value)
		if fileName == "" {
			continue
		}
		if _, ok := seen[fileName]; ok {
			continue
		}
		seen[fileName] = struct{}{}
		result = append(result, fileName)
	}
	return result
}

var errUnsupportedPluginContentEncoding = errors.New("unsupported content encoding in plugin management request")

func deletePluginRequestHeaders(header http.Header, names ...string) {
	if header == nil {
		return
	}
	for k := range header {
		for _, name := range names {
			if strings.EqualFold(k, name) {
				delete(header, k)
				break
			}
		}
	}
}

func hasUnsupportedPluginContentEncoding(header http.Header) bool {
	if header == nil {
		return false
	}
	for k, values := range header {
		if !strings.EqualFold(k, "Connection") {
			continue
		}
		for _, raw := range values {
			for _, part := range strings.Split(raw, ",") {
				if strings.EqualFold(strings.TrimSpace(part), "Content-Encoding") {
					return true
				}
			}
		}
	}
	for k, values := range header {
		if !strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		if len(values) == 0 {
			return true
		}
		for _, value := range values {
			if strings.TrimSpace(value) == "" {
				return true
			}
			for _, token := range strings.Split(value, ",") {
				if !strings.EqualFold(strings.TrimSpace(token), "identity") {
					return true
				}
			}
		}
	}
	return false
}

func restoreRequestBody(r *http.Request, body []byte) {
	if r == nil {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.TransferEncoding = nil
	r.Trailer = nil
	if r.Header != nil {
		deletePluginRequestHeaders(r.Header, "Transfer-Encoding", "Trailer")
		r.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
	}
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
}

func closeUnreadProxyBody(w http.ResponseWriter, r *http.Request) {
	if r == nil || r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		return
	}
	if !r.ProtoAtLeast(2, 0) {
		w.Header().Set("Connection", "close")
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0))
}

func enforcePluginResourceBodyLimit(r *http.Request) error {
	if r == nil || r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		if r != nil {
			r.Trailer = nil
			deletePluginRequestHeaders(r.Header, "Trailer")
		}
		return nil
	}
	if r.ContentLength > maxPluginManagementOriginBodyBytes {
		return errPluginManagementBodyTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPluginManagementOriginBodyBytes+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > maxPluginManagementOriginBodyBytes {
		return errPluginManagementBodyTooLarge
	}
	if errClose := r.Body.Close(); errClose != nil {
		return errClose
	}
	restoreRequestBody(r, raw)
	return nil
}

func splitUnquotedContentTypes(raw string) []string {
	var parts []string
	inQuotes := false
	escaped := false
	start := 0
	for i := 0; i < len(raw); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch raw[i] {
		case '\\':
			if inQuotes {
				escaped = true
			}
		case '"':
			inQuotes = !inQuotes
		case ',':
			if !inQuotes {
				parts = append(parts, raw[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, raw[start:])
	return parts
}

func hasJSONContentType(header http.Header) bool {
	if header == nil {
		return false
	}
	for _, value := range header.Values("Content-Type") {
		for _, part := range splitUnquotedContentTypes(value) {
			if isJSONContentType(part) {
				return true
			}
		}
	}
	return false
}

func hasMultipleContentTypes(header http.Header) bool {
	if header == nil {
		return false
	}
	values := header.Values("Content-Type")
	if len(values) > 1 {
		return true
	}
	return len(values) == 1 && len(splitUnquotedContentTypes(values[0])) > 1
}

func rewriteCodexInviteOrigin(header http.Header, target *url.URL) {
	if header == nil || target == nil || len(header.Values(codexInviteOriginHeader)) == 0 {
		return
	}
	hasValue := false
	for _, value := range header.Values(codexInviteOriginHeader) {
		if strings.TrimSpace(value) != "" {
			hasValue = true
			break
		}
	}
	if !hasValue {
		header.Del(codexInviteOriginHeader)
		return
	}
	origin := target.Scheme + "://" + target.Host
	if origin == "://" {
		return
	}
	header.Set(codexInviteOriginHeader, origin)
}

func isPluginJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func trimPluginJSONWhitespaceAndBOM(raw []byte) []byte {
	start := 0
	for start < len(raw) && isPluginJSONWhitespace(raw[start]) {
		start++
	}
	if bytes.HasPrefix(raw[start:], []byte("\xef\xbb\xbf")) {
		start += 3
		for start < len(raw) && isPluginJSONWhitespace(raw[start]) {
			start++
		}
	}
	end := len(raw)
	for end > start && isPluginJSONWhitespace(raw[end-1]) {
		end--
	}
	return raw[start:end]
}

func rewritePluginManagementOriginBody(r *http.Request, target *url.URL) error {
	return rewritePluginManagementOriginBodyWithLimit(r, target, maxPluginManagementOriginBodyBytes)
}

func rewritePluginManagementOriginBodyWithLimit(r *http.Request, target *url.URL, limitBytes int64) error {
	if r == nil || target == nil || (r.URL != nil && IsCPAPluginResourcePath(r.URL.Path)) {
		return nil
	}
	if limitBytes <= 0 {
		limitBytes = maxPluginManagementOriginBodyBytes
	}
	if hasUnsupportedPluginContentEncoding(r.Header) {
		return errUnsupportedPluginContentEncoding
	}
	if r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		r.Trailer = nil
		deletePluginRequestHeaders(r.Header, "Trailer")
		return nil
	}

	jsonCT := hasJSONContentType(r.Header)
	multipleCT := hasMultipleContentTypes(r.Header)

	var raw []byte
	if !jsonCT {
		const peekChunkSize = 512
		const maxConsecutiveEmptyReads = 100
		var peeked []byte
		scanIdx := 0
		bomChecked := false
		eof := false
		foundNonWS := false
		var firstByte byte
		emptyReads := 0

		for !foundNonWS {
			for scanIdx < len(peeked) {
				b := peeked[scanIdx]
				if isPluginJSONWhitespace(b) {
					scanIdx++
					continue
				}
				if !bomChecked && b == 0xef {
					if rem := len(peeked) - scanIdx; rem == 2 && peeked[scanIdx+1] != 0xbb {
						bomChecked = true
						firstByte = b
						foundNonWS = true
						break
					} else if rem < 3 {
						if !eof {
							break
						}
						bomChecked = true
						firstByte = b
						foundNonWS = true
						break
					}
					bomChecked = true
					if peeked[scanIdx+1] == 0xbb && peeked[scanIdx+2] == 0xbf {
						scanIdx += 3
						continue
					}
					firstByte = b
					foundNonWS = true
					break
				}
				firstByte = b
				foundNonWS = true
				break
			}
			if foundNonWS {
				break
			}
			if int64(len(peeked)) > limitBytes {
				return errPluginManagementBodyTooLarge
			}
			if eof {
				if errClose := r.Body.Close(); errClose != nil {
					return errClose
				}
				restoreRequestBody(r, peeked)
				return nil
			}
			remaining := limitBytes + 1 - int64(len(peeked))
			if remaining <= 0 {
				return errPluginManagementBodyTooLarge
			}
			chunkSize := peekChunkSize
			if remaining < int64(chunkSize) {
				chunkSize = int(remaining)
			}
			buf := make([]byte, chunkSize)
			n, err := r.Body.Read(buf)
			if n > 0 {
				emptyReads = 0
				peeked = append(peeked, buf[:n]...)
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					eof = true
					continue
				}
				return err
			}
			if n == 0 {
				emptyReads++
				if emptyReads >= maxConsecutiveEmptyReads {
					return io.ErrNoProgress
				}
			}
		}

		if firstByte != '{' {
			if eof {
				if errClose := r.Body.Close(); errClose != nil {
					return errClose
				}
				restoreRequestBody(r, peeked)
				return nil
			}
			r.Trailer = nil
			deletePluginRequestHeaders(r.Header, "Trailer")
			origBody := r.Body
			r.Body = struct {
				io.Reader
				io.Closer
			}{
				Reader: io.MultiReader(bytes.NewReader(peeked), origBody),
				Closer: origBody,
			}
			return nil
		}

		if r.ContentLength > limitBytes || int64(len(peeked)) > limitBytes {
			return errPluginManagementBodyTooLarge
		}
		if eof {
			raw = peeked
		} else {
			remainingLimit := limitBytes + 1 - int64(len(peeked))
			rest, err := io.ReadAll(io.LimitReader(r.Body, remainingLimit))
			if err != nil {
				return err
			}
			raw = append(peeked, rest...)
			if int64(len(raw)) > limitBytes {
				return errPluginManagementBodyTooLarge
			}
		}
		if errClose := r.Body.Close(); errClose != nil {
			return errClose
		}
	} else {
		if r.ContentLength > limitBytes {
			return errPluginManagementBodyTooLarge
		}
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, limitBytes+1))
		if err != nil {
			return err
		}
		if int64(len(raw)) > limitBytes {
			return errPluginManagementBodyTooLarge
		}
		if errClose := r.Body.Close(); errClose != nil {
			return errClose
		}
		if multipleCT {
			r.Header.Set("Content-Type", "application/json")
		}
	}

	trimmedNoBOM := trimPluginJSONWhitespaceAndBOM(raw)
	if len(trimmedNoBOM) == 0 {
		if multipleCT {
			return errors.New("ambiguous Content-Type headers with empty JSON body")
		}
		restoreRequestBody(r, raw)
		return nil
	}

	if trimmedNoBOM[0] == '{' {
		var payload map[string]json.RawMessage
		dec := json.NewDecoder(bytes.NewReader(trimmedNoBOM))
		if errDecode := dec.Decode(&payload); errDecode != nil {
			if multipleCT {
				return errors.New("ambiguous Content-Type headers with invalid JSON body")
			}
			return errors.New("invalid JSON object in plugin management request body")
		}
		if _, errTok := dec.Token(); errTok != io.EOF {
			return errors.New("unexpected trailing data after JSON object")
		}

		var matchingKeys []string
		for k := range payload {
			if strings.EqualFold(k, managementOriginJSONField) {
				matchingKeys = append(matchingKeys, k)
			}
		}
		if len(matchingKeys) == 0 {
			restoreRequestBody(r, raw)
			return nil
		}

		origin := target.Scheme + "://" + target.Host
		if origin == "://" {
			restoreRequestBody(r, raw)
			return nil
		}
		encodedOrigin, errMarshal := json.Marshal(origin)
		if errMarshal != nil {
			restoreRequestBody(r, raw)
			return errMarshal
		}
		for _, k := range matchingKeys {
			delete(payload, k)
		}
		payload[managementOriginJSONField] = encodedOrigin
		next, errMarshal := json.Marshal(payload)
		if errMarshal != nil {
			restoreRequestBody(r, raw)
			return errMarshal
		}
		restoreRequestBody(r, next)
		return nil
	}

	if !json.Valid(trimmedNoBOM) {
		if multipleCT {
			return errors.New("ambiguous Content-Type headers with invalid JSON body")
		}
		return errors.New("invalid JSON in plugin management request body")
	}
	restoreRequestBody(r, raw)
	return nil
}

func isJSONContentType(value string) bool {
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(value, ";")[0]))
	return contentType == "application/json" || strings.HasSuffix(contentType, "+json")
}

func (s *Service) ProxyModelList(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	if !IsCanonicalProxyRequest(r) || !isModelListPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, writeError, errors.New("model list proxy path must be /v1/models"))
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	setup, ok, err := s.resolveSetup(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusPreconditionRequired, errors.New("usage service is not configured"))
		return
	}
	target, err := url.Parse(setup.CPAUpstreamURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		sanitizeUpstreamProxyHeaders(req.Header, false)
		req.Trailer = nil
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.Host = target.Host
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		if response == nil || response.StatusCode < http.StatusOK {
			return errUpstreamInformationalStatus
		}
		clearResponseTrailers(response)
		stripUpstreamSetCookieHeaders(response.Header)
		stripUpstreamCORSHeaders(response.Header)
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		writeError(w, http.StatusBadGateway, err)
	}
	proxy.ServeHTTP(newNoInformationalResponseWriter(w), stripInboundTeForReverseProxy(r))
}

func isModelListPath(path string) bool {
	cleaned := strings.TrimRight(path, "/")
	return cleaned == "/v1/models" || cleaned == "/models"
}

func isManagementPath(path string) bool {
	return isStrictManagementPath(path)
}

func isStrictManagementPath(path string) bool {
	return path == "/v0/management" || strings.HasPrefix(path, "/v0/management/")
}

func IsCPAPluginManagementPath(path string) bool {
	if !isCanonicalDecodedProxyPath(path) {
		return false
	}
	cleaned := strings.TrimRight(path, "/")
	if !strings.HasPrefix(cleaned, cpaManagementPrefix+"/") {
		return false
	}
	rest := strings.TrimPrefix(cleaned, cpaManagementPrefix+"/")
	head, _, _ := strings.Cut(rest, "/")
	if head == "" || head[0] == '-' || head[0] == '.' {
		return false
	}
	lowerHead := strings.ToLower(head)
	if _, reserved := cpaBuiltinManagementPathHeads[lowerHead]; reserved {
		return false
	}
	if !strings.Contains(rest, "/") && strings.HasSuffix(lowerHead, "-auth-url") && len(lowerHead) > len("-auth-url") {
		return false
	}
	return true
}

func IsCPAPluginResourcePath(path string) bool {
	if !isCanonicalDecodedProxyPath(path) {
		return false
	}
	cleaned := strings.TrimRight(path, "/")
	return cleaned == cpaPluginResourcePrefix || strings.HasPrefix(cleaned, cpaPluginResourcePrefix+"/")
}

// IsCPAV8APIKeysFamilyPath matches only canonical CPA v8 upstream provider
// family endpoints under /v8/management/config/api-keys/<family>.
func IsCPAV8APIKeysFamilyPath(requestPath string) (family string, ok bool) {
	const prefix = cpaV8APIKeysConfigPath + "/"
	if !strings.HasPrefix(requestPath, prefix) {
		return "", false
	}
	family = strings.TrimPrefix(requestPath, prefix)
	switch family {
	case "gemini",
		"interactions",
		"vertex",
		"codex",
		"claude",
		"xai",
		"meta",
		"openai-compatibility":
		return family, true
	default:
		return "", false
	}
}

// IsCPAV8APIKeysConfigPath matches only the CPA v8 API-key root endpoint or one
// of the eight whitelisted upstream provider family endpoints.
func IsCPAV8APIKeysConfigPath(requestPath string) bool {
	if requestPath == cpaV8APIKeysConfigPath {
		return true
	}
	_, ok := IsCPAV8APIKeysFamilyPath(requestPath)
	return ok
}

// IsCPAV8APIKeysMethodAllowed reports whether method is permitted on a
// canonical CPA v8 API-key configuration path: GET on the root or any
// whitelisted family endpoint, and PUT on whitelisted family endpoints only.
func IsCPAV8APIKeysMethodAllowed(requestPath, method string) bool {
	if !IsCPAV8APIKeysConfigPath(requestPath) {
		return false
	}
	switch method {
	case http.MethodGet:
		return true
	case http.MethodPut:
		_, isFamily := IsCPAV8APIKeysFamilyPath(requestPath)
		return isFamily
	default:
		return false
	}
}

func isCPAV8APIKeysSubtree(requestPath string) bool {
	return requestPath == cpaV8APIKeysConfigPath || strings.HasPrefix(requestPath, cpaV8APIKeysConfigPath+"/")
}

// IsCPAV8ModelsRefreshPath matches only the exact CPA v8 upstream model refresh
// endpoint so no sibling or nested path under /v8/management/models is exposed.
func IsCPAV8ModelsRefreshPath(path string) bool {
	return path == cpaV8ModelsRefreshPath
}

// IsCPAV8CredentialsPath matches only the exact CPA v8 credentials list
// endpoint (`GET /v8/management/credentials`) so no sibling or nested path
// under /v8/management/credentials is exposed.
func IsCPAV8CredentialsPath(path string) bool {
	return path == cpaV8CredentialsPath
}

func isCPAV8CredentialsSubtree(requestPath string) bool {
	return requestPath == cpaV8CredentialsPath || strings.HasPrefix(requestPath, cpaV8CredentialsPath+"/")
}

// CPAV8OAuthAllowedMethod returns the single HTTP method permitted on an exact
// CPA v8 OAuth SIWC management path, or an empty string for any other path.
func CPAV8OAuthAllowedMethod(path string) string {
	switch path {
	case cpaV8OAuthSIWCBindPath:
		return http.MethodPost
	case cpaV8OAuthCallbackPath:
		return http.MethodPost
	case cpaV8OAuthStatusPath:
		return http.MethodGet
	case cpaV8OAuthSessionPath:
		return http.MethodDelete
	default:
		return ""
	}
}

// IsCPAV8OAuthPath matches only the four exact CPA v8 OAuth SIWC management
// endpoints, with no prefix wildcard.
func IsCPAV8OAuthPath(path string) bool {
	return CPAV8OAuthAllowedMethod(path) != ""
}

func isCPAV8OAuthSubtree(requestPath string) bool {
	return requestPath == cpaV8OAuthPrefix || strings.HasPrefix(requestPath, cpaV8OAuthPrefix+"/")
}

func isValidCPAV8PluginID(id string) bool {
	if len(id) == 0 || len(id) > 128 || strings.Contains(id, "..") {
		return false
	}
	for index := range len(id) {
		ch := id[index]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if index == 0 {
			if !isAlphaNum {
				return false
			}
			continue
		}
		if !isAlphaNum && ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

// IsCPAV8PluginQuotaPath matches only the exact 5-segment canonical CPA v8
// plugin quota path `/v8/management/plugins/<id>/quota` with a valid plugin ID.
func IsCPAV8PluginQuotaPath(requestPath string) bool {
	const prefix = cpaV8PluginsPrefix + "/"
	const suffix = "/quota"
	if len(requestPath) <= len(prefix)+len(suffix) {
		return false
	}
	if !strings.HasPrefix(requestPath, prefix) || !strings.HasSuffix(requestPath, suffix) {
		return false
	}
	pluginID := requestPath[len(prefix) : len(requestPath)-len(suffix)]
	return isValidCPAV8PluginID(pluginID)
}

// CPAV8PluginQuotaMethodAllowed reports whether method is permitted on the
// whitelisted CPA v8 plugin quota endpoint (GET and POST only).
func CPAV8PluginQuotaMethodAllowed(method string) bool {
	return method == http.MethodGet || method == http.MethodPost
}

func isCPAV8PluginsSubtree(requestPath string) bool {
	return requestPath == cpaV8PluginsPrefix || strings.HasPrefix(requestPath, cpaV8PluginsPrefix+"/")
}

// IsCPAV8PluginRoutePath matches canonical CPA v8 scoped plugin management
// routes `/v8/management/plugin-routes/<id>/<subpath...>`.
func IsCPAV8PluginRoutePath(requestPath string) bool {
	const prefix = cpaV8PluginRoutesPrefix + "/"
	if !isCanonicalDecodedProxyPath(requestPath) || !strings.HasPrefix(requestPath, prefix) || strings.HasSuffix(requestPath, "/") {
		return false
	}
	rest := strings.TrimPrefix(requestPath, prefix)
	pluginID, subpath, hasSubpath := strings.Cut(rest, "/")
	if !hasSubpath || subpath == "" || !isValidCPAV8PluginID(pluginID) {
		return false
	}
	if strings.ContainsAny(subpath, ":*") {
		return false
	}
	return true
}

// IsCPAV8PluginExtensionManifestPath reports whether requestPath matches the
// canonical CPA v8 plugin extension manifest route
// `/v8/management/plugin-routes/<id>/cpamp-ext/<id>/manifest` with the same
// valid plugin ID in both segments.
func IsCPAV8PluginExtensionManifestPath(requestPath string) bool {
	if !IsCPAV8PluginRoutePath(requestPath) {
		return false
	}
	const prefix = cpaV8PluginRoutesPrefix + "/"
	rest := strings.TrimPrefix(requestPath, prefix)
	pluginID, _, hasSubpath := strings.Cut(rest, "/")
	if !hasSubpath || !isValidCPAV8PluginID(pluginID) {
		return false
	}
	return requestPath == prefix+pluginID+"/cpamp-ext/"+pluginID+"/manifest"
}

// CPAV8PluginRouteMethodAllowed reports whether method is permitted on CPA v8
// scoped plugin management routes (GET, POST, PUT, PATCH, DELETE, HEAD).
func CPAV8PluginRouteMethodAllowed(method string) bool {
	return pluginManagementMethodAllowed(method)
}

func isCPAV8PluginRoutesSubtree(requestPath string) bool {
	return requestPath == cpaV8PluginRoutesPrefix || strings.HasPrefix(requestPath, cpaV8PluginRoutesPrefix+"/")
}

// IsUnexposedCPAV8ManagementSubtreePath reports whether requestPath falls
// inside one of the CPA v8 management subtrees Manager guards (/config/api-keys/*,
// /models/refresh/*, /credentials/*, /oauth/*, /plugins/*) without matching a
// whitelisted endpoint.
func IsUnexposedCPAV8ManagementSubtreePath(requestPath string) bool {
	return isCPAV8ManagementSubtree(requestPath) && !IsCPAV8ManagementPath(requestPath)
}

// IsCanonicalV8APIKeysConfigRequest reports whether r is the one shape of the v8
// API-key subtree this proxy forwards.
func IsCanonicalV8APIKeysConfigRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8APIKeysConfigPath(r.URL.Path)
}

// IsNonCanonicalV8APIKeysConfigRequest reports whether r is a request for the v8
// API-key subtree that must be refused before ServeMux rewrites it. ServeMux
// answers a dirty path with a 301 onto the cleaned one, so a client that follows
// the redirect — still holding its admin header — would turn a refused shape into
// an admitted read. Both the raw path and the path ServeMux would clean it into
// are checked, because a duplicate slash in the leading segments no longer
// starts with the subtree prefix.
func IsNonCanonicalV8APIKeysConfigRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8APIKeysConfigPath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8APIKeysSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8APIKeysSubtree(cleaned) || isCPAV8APIKeysSubtree(strings.TrimSuffix(cleaned, "/"))
}

// IsCanonicalV8ModelsRefreshRequest reports whether r is the canonical POST
// target for the CPA v8 upstream model refresh route.
func IsCanonicalV8ModelsRefreshRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8ModelsRefreshPath(r.URL.Path)
}

// IsNonCanonicalV8ModelsRefreshRequest reports whether r is a dirty path that
// ServeMux would clean onto /v8/management/models/refresh and must be refused
// with 404 before any redirect can happen.
func IsNonCanonicalV8ModelsRefreshRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8ModelsRefreshPath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if IsCPAV8ModelsRefreshPath(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return IsCPAV8ModelsRefreshPath(cleaned) || IsCPAV8ModelsRefreshPath(strings.TrimSuffix(cleaned, "/"))
}

// IsCanonicalV8CredentialsRequest reports whether r targets the exact CPA v8
// credentials list route in canonical URL form.
func IsCanonicalV8CredentialsRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8CredentialsPath(r.URL.Path)
}

// IsNonCanonicalV8CredentialsRequest reports whether r is a dirty path
// targeting or traversing /v8/management/credentials that must be refused with
// 404 before ServeMux can 301-redirect it.
func IsNonCanonicalV8CredentialsRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8CredentialsPath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8CredentialsSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8CredentialsSubtree(cleaned) || isCPAV8CredentialsSubtree(strings.TrimSuffix(cleaned, "/"))
}

// IsCanonicalV8OAuthRequest reports whether r targets one of the four exact CPA
// v8 OAuth SIWC management paths in canonical URL form.
func IsCanonicalV8OAuthRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8OAuthPath(r.URL.Path)
}

// IsNonCanonicalV8OAuthRequest reports whether r is a dirty path targeting or
// traversing the CPA v8 OAuth management subtree that must be refused with 404
// before ServeMux can 301-redirect it.
func IsNonCanonicalV8OAuthRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8OAuthPath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8OAuthSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8OAuthSubtree(cleaned) || isCPAV8OAuthSubtree(strings.TrimSuffix(cleaned, "/"))
}

// IsCanonicalV8PluginQuotaRequest reports whether r targets the exact CPA v8
// plugin quota endpoint in canonical URL form.
func IsCanonicalV8PluginQuotaRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8PluginQuotaPath(r.URL.Path)
}

// IsNonCanonicalV8PluginQuotaRequest reports whether r is a dirty path
// targeting or traversing the CPA v8 plugins subtree that must be refused with
// 404 before ServeMux can 301-redirect it.
func IsNonCanonicalV8PluginQuotaRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8PluginQuotaPath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8PluginsSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8PluginsSubtree(cleaned) || isCPAV8PluginsSubtree(strings.TrimSuffix(cleaned, "/"))
}

// IsCanonicalV8PluginRouteRequest reports whether r targets a canonical CPA v8
// scoped plugin management route.
func IsCanonicalV8PluginRouteRequest(r *http.Request) bool {
	return IsCanonicalProxyRequest(r) && IsCPAV8PluginRoutePath(r.URL.Path)
}

// IsNonCanonicalV8PluginRouteRequest reports whether r is a dirty path targeting
// or traversing /v8/management/plugin-routes that must be refused with 404.
func IsNonCanonicalV8PluginRouteRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	if strings.HasSuffix(r.URL.Path, "/") && IsCPAV8PluginRoutePath(strings.TrimSuffix(r.URL.Path, "/")) {
		return true
	}
	if IsCanonicalProxyRequest(r) {
		return false
	}
	if isCPAV8PluginRoutesSubtree(r.URL.Path) {
		return true
	}
	cleaned := cleanRequestPath(r.URL.Path)
	return isCPAV8PluginRoutesSubtree(cleaned) || isCPAV8PluginRoutesSubtree(strings.TrimSuffix(cleaned, "/"))
}

// cleanRequestPath mirrors the cleaning http.ServeMux performs before dispatch:
// duplicate slashes collapse, dot segments resolve, and a trailing slash survives.
func cleanRequestPath(requestPath string) string {
	cleaned := path.Clean("/" + requestPath)
	if strings.HasSuffix(requestPath, "/") && cleaned != "/" {
		cleaned += "/"
	}
	return cleaned
}

func (s *Service) resolveSetup(ctx context.Context) (store.Setup, bool, error) {
	if override, ok := savedSetupOverride(ctx); ok {
		return override, true, nil
	}
	if upstreamURL, ok := upstreamURLOverride(ctx); ok {
		return store.Setup{CPAUpstreamURL: upstreamURL}, true, nil
	}
	return s.managerConfigService.ResolveSetup(ctx)
}
