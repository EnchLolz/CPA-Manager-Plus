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
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type Service struct {
	managerConfigService *managerconfig.Service
	store                *store.Store
	authFileMutations    *cpaauthfiles.MutationCoordinator
	callerAuthGuard      callerAuthGuard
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
	selector     string
	physicalName string
	identities   []cpaauthfiles.Identity
}

type authFileFieldsMutation struct {
	selector        string
	identity        cpaauthfiles.Identity
	legacy          bool
	touchesDisabled bool
}

type authFileWriteMutation struct {
	physicalName    string
	identities      []cpaauthfiles.Identity
	contentSHA256   string
	uploadedContent []byte
}

const cpaPluginResourcePrefix = "/v0/resource/plugins"
const cpaManagementPrefix = "/v0/management"

// cpaV8APIKeysConfigPath is the only CPA v8 management subtree Manager Server
// forwards. Other v8 routes stay unreachable because the auth-file and config
// mutation guards in this package only recognize their v0 paths.
const cpaV8APIKeysConfigPath = "/v8/management/config/api-keys"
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
const authFileOwnershipPersistenceTimeout = 5 * time.Second

var errAuthFileMutationBodyTooLarge = errors.New("auth file mutation body is too large")
var errPluginManagementBodyTooLarge = errors.New("plugin management request body is too large")
var cpaBuiltinManagementPathHeads = map[string]struct{}{
	"account-action-candidates": {},
	"accounts":                  {},
	"api-call":                  {},
	"api-key-aliases":           {},
	"api-key-usage":             {},
	"auth-files":                {},
	"codex-inspection":          {},
	"config":                    {},
	"dashboard":                 {},
	"model-prices":              {},
	"monitoring":                {},
	"plugin-store":              {},
	"plugins":                   {},
	"reload":                    {},
	"usage":                     {},
	"usage-statistics-enabled":  {},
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
	if len(stores) > 0 {
		service.store = stores[0]
	}
	return service
}

func (s *Service) ProxyManagement(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) {
		rejectNonCanonicalRequest(w, r, writeError, errNonCanonicalProxyRequestPath)
		return
	}
	s.proxyWithSavedManagementKey(w, r, writeError)
}

func (s *Service) ProxyPluginManagement(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be a CPA plugin management path"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, true)
}

func (s *Service) ProxyPluginManagementWithCallerAuth(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be a CPA plugin management path"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, false, true)
}

func (s *Service) ProxyPluginResource(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginResourcePath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be under /v0/resource/plugins/"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, true)
}

func (s *Service) ProxyPluginResourceWithCallerAuth(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) || !IsCPAPluginResourcePath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be under /v0/resource/plugins/"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, false, true)
}

func (s *Service) proxyWithSavedManagementKey(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) || !isManagementPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be under /v0/management/"))
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

// ProxyV8APIKeysConfig forwards read-only CPA v8 provider API-key group views,
// which carry group names that the flattened v0 key lists drop.
func (s *Service) ProxyV8APIKeysConfig(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	methodNotAllowed = wrapMethodNotAllowedClosingUnreadBody(r, methodNotAllowed)
	if !IsCanonicalProxyRequest(r) || !IsCPAV8APIKeysConfigPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("proxy path must be under "+cpaV8APIKeysConfigPath))
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	s.proxyToSavedSetup(w, r, writeError, true, false)
}

func (s *Service) proxyToSavedSetup(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), useSavedManagementKey bool, rewritePluginOrigin bool) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	if !IsCanonicalProxyRequest(r) {
		rejectNonCanonicalRequest(w, r, writeError, errNonCanonicalProxyRequestPath)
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
	if rewritePluginOrigin {
		var bodyErr error
		if r.URL != nil && IsCPAPluginResourcePath(r.URL.Path) {
			if hasUnsupportedPluginContentEncoding(r.Header) {
				bodyErr = errUnsupportedPluginContentEncoding
			} else {
				bodyErr = enforcePluginResourceBodyLimit(r)
			}
		} else if !useSavedManagementKey {
			if hasUnsupportedPluginContentEncoding(r.Header) {
				bodyErr = errUnsupportedPluginContentEncoding
			} else {
				bodyErr = enforcePluginResourceBodyLimit(r)
				if bodyErr == nil {
					bodyErr = rewritePluginManagementOriginBody(r, target)
				}
			}
		} else {
			bodyErr = rewritePluginManagementOriginBody(r, target)
		}
		if bodyErr != nil {
			closeUnreadProxyBody(w, r)
			status := http.StatusBadRequest
			switch {
			case errors.Is(bodyErr, errPluginManagementBodyTooLarge):
				status = http.StatusRequestEntityTooLarge
			case errors.Is(bodyErr, errUnsupportedPluginContentEncoding):
				status = http.StatusUnsupportedMediaType
			}
			writeError(w, status, bodyErr)
			return
		}
	}
	ownershipMutation, err := inspectAuthFileOwnershipMutation(r)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errAuthFileMutationBodyTooLarge) {
			status = http.StatusRequestEntityTooLarge
		} else if errors.Is(err, errUnsupportedAuthFileContentEncoding) {
			status = http.StatusUnsupportedMediaType
		}
		CloseUnreadRequestBody(w, r)
		writeError(w, status, err)
		return
	}
	releaseAuthFileMutation, err := s.acquireAuthFileMutation(r.Context(), ownershipMutation)
	if err != nil {
		writeError(w, http.StatusRequestTimeout, err)
		return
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
	revokedOwnership, err := s.revokeInspectionOwnershipDetached(r.Context(), ownershipMutation)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if ownershipMutation.clearAll {
		ownershipMutation.fileNames = ownershipFileNames(revokedOwnership)
	}
	callerAuthThrottled := false
	if !useSavedManagementKey && !IsCPAPluginResourcePath(r.URL.Path) {
		callerKey := extractCallerManagementKey(r.Header)
		if !matchesSavedManagementKey(callerKey, setup.ManagementKey) {
			s.callerAuthGuard.inFlightMu.Lock()
			defer s.callerAuthGuard.inFlightMu.Unlock()
			if s.callerAuthGuard.isBlocked(s.callerAuthGuard.currentTime()) {
				writeError(w, http.StatusTooManyRequests, errors.New("too many failed plugin management authentication attempts"))
				return
			}
			callerAuthThrottled = true
		}
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.Host = target.Host
		req.Trailer = nil
		hadInviteOrigin := rewritePluginOrigin && hasNonEmptyHeaderValue(req.Header, codexInviteOriginHeader)
		sanitizeUpstreamProxyHeaders(req.Header, useSavedManagementKey)
		if useSavedManagementKey {
			req.Header.Set("Authorization", "Bearer "+setup.ManagementKey)
		}
		if rewritePluginOrigin {
			deleteHeaderCaseInsensitive(req.Header, "Referer")
			deleteHeaderCaseInsensitive(req.Header, codexInviteOriginHeader)
			if hadInviteOrigin && target.Scheme != "" && target.Host != "" {
				req.Header.Set(codexInviteOriginHeader, "placeholder")
				rewriteCodexInviteOrigin(req.Header, target)
			}
		}
		req.Header.Del(authFilePhysicalNameHeader)
		req.Header.Del(authFileDeleteIdentitiesHeader)
		req.Header.Del(authFileMutationIdentityHeader)
		req.Header.Del(authFileWriteIdentitiesHeader)
		req.Header.Del(authFileWriteContentSHA256Header)
		if ownershipMutation.clearAll || len(ownershipMutation.fileNames) > 0 || len(ownershipMutation.ownershipTargets) > 0 {
			req.Header.Set("Accept-Encoding", "identity")
		}
	}
	responseProcessed := false
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		if !responseProcessed {
			if restoreErr := s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership); restoreErr != nil {
				proxyErr = fmt.Errorf("%w; restore inspection ownership: %v", proxyErr, restoreErr)
			}
		}
		writeError(w, http.StatusBadGateway, proxyErr)
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		if response == nil || response.StatusCode < http.StatusOK {
			return errUnexpectedUpstreamInformationalResponse
		}
		responseProcessed = true
		stripUpstreamCORSHeaders(response.Header)
		if callerAuthThrottled {
			s.callerAuthGuard.recordOutcome(response.StatusCode, s.callerAuthGuard.currentTime())
		} else if useSavedManagementKey && !IsCPAPluginResourcePath(r.URL.Path) && response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
			s.callerAuthGuard.reset()
		}
		if response.StatusCode >= http.StatusMultipleChoices {
			clearUpstreamResponseTrailers(response)
			return s.restoreInspectionOwnershipDetached(r.Context(), revokedOwnership)
		}
		mutation, err := successfulAuthFileOwnershipMutation(response, ownershipMutation)
		if err != nil {
			// The upstream request may already have succeeded. Keep ownership revoked
			// when a 2xx response cannot be interpreted, otherwise a later automatic
			// recovery could overwrite the user's manual auth-file mutation.
			return err
		}
		clearUpstreamResponseTrailers(response)
		return s.restoreInspectionOwnershipDetached(r.Context(), ownershipItemsNotMutated(revokedOwnership, mutation))
	}
	proxy.ServeHTTP(newNoInformationalResponseWriter(w), sanitizeInboundProxyRequest(r))
}

func (s *Service) acquireAuthFileMutation(
	ctx context.Context,
	mutation authFileOwnershipMutation,
) (func(), error) {
	keys, all := authFileMutationLockTargets(mutation)
	if !all && len(keys) == 0 {
		return func() {}, nil
	}
	if s == nil || s.authFileMutations == nil {
		return nil, cpaauthfiles.ErrMutationCoordinatorUnavailable
	}
	if all {
		return s.authFileMutations.AcquireAll(ctx)
	}
	return s.authFileMutations.Acquire(ctx, keys...)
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
	return s.prepareAuthFileWriteMutation(ctx, setup, prepared)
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
	if strings.TrimRight(r.URL.Path, "/") == "/v0/management/auth-files" {
		forwardSelector = mutation.statusMutation.selector
	}
	if err := rewriteAuthFileStatusMutationRequest(r, target, forwardSelector); err != nil {
		return authFileOwnershipMutation{}, err
	}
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
			return authFileOwnershipMutation{}, fmt.Errorf("%w: delete identity is required", cpaauthfiles.ErrAuthFileNotFound)
		}
		client := cpaauthfiles.New(nil)
		var target cpaauthfiles.StatusMutationTarget
		var err error
		if requestedSelector == physicalName {
			target, err = client.ResolveSourceFileStatusMutationTarget(
				ctx,
				setup.CPAUpstreamURL,
				setup.ManagementKey,
				physicalName,
				"",
			)
		} else {
			target, err = client.ResolveStatusMutationTarget(
				ctx,
				setup.CPAUpstreamURL,
				setup.ManagementKey,
				requestedSelector,
				"",
			)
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
		return mutation, nil
	}

	requestedSelector := strings.TrimSpace(deleteMutation.selector)
	physicalName := strings.TrimSpace(deleteMutation.physicalName)
	physicalDeleteRequested := physicalName != "" && requestedSelector == physicalName
	client := cpaauthfiles.New(nil)
	var target cpaauthfiles.DeleteMutationTarget
	var err error
	if len(deleteMutation.identities) == 1 && !physicalDeleteRequested {
		target, err = client.ResolveVerifiedDeleteMutationTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			deleteMutation.identities[0],
		)
	} else {
		target, err = client.ResolveVerifiedPhysicalFileDeleteTarget(
			ctx,
			setup.CPAUpstreamURL,
			setup.ManagementKey,
			deleteMutation.identities,
		)
	}
	if err != nil {
		return authFileOwnershipMutation{}, err
	}

	if physicalName == "" {
		physicalName = strings.TrimSpace(target.File.Name)
	}
	forwardSelector := strings.TrimSpace(target.Selector)
	if requestedSelector == physicalName {
		forwardSelector = physicalName
	} else if requestedSelector != "" && requestedSelector != forwardSelector {
		return authFileOwnershipMutation{}, fmt.Errorf(
			"%w: delete selector mismatch (expected %q or %q, got %q)",
			cpaauthfiles.ErrIdentityMismatch,
			forwardSelector,
			physicalName,
			requestedSelector,
		)
	}
	if forwardSelector == "" {
		return authFileOwnershipMutation{}, fmt.Errorf("%w: delete selector is empty", cpaauthfiles.ErrAuthFileNotFound)
	}

	query := r.URL.Query()
	query.Set("name", forwardSelector)
	r.URL.RawQuery = query.Encode()
	mutation.fileNames = []string{strings.TrimSpace(target.File.Name)}
	mutation.ownershipTargets = nil
	return mutation, nil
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
	var target cpaauthfiles.StatusMutationTarget
	var err error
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
	}
	return mutation, nil
}

func (s *Service) prepareAuthFileWriteMutation(
	ctx context.Context,
	setup store.Setup,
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
	// Verified writes are the Manager fallback for credential-scoped field patches.
	// Preserve inspection ownership only when both downloaded and uploaded content
	// decode cleanly and keep the exact same disabled state.
	if authFileDisabledFingerprintEqual(content, writeMutation.uploadedContent) {
		mutation.fileNames = nil
		mutation.ownershipTargets = nil
	}
	writeMutation.uploadedContent = nil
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
	isAuthFileWriteAuxPath := path == "/v0/management/auth-files/refresh" ||
		path == "/v0/management/vertex/import" ||
		path == "/v0/management/oauth-callback"
	if path != "/v0/management/auth-files" &&
		path != "/v0/management/auth-files/status" &&
		path != "/v0/management/auth-files/fields" &&
		!isAuthFileWriteAuxPath {
		return authFileOwnershipMutation{}, nil
	}
	if (r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodDelete) &&
		hasUnsupportedContentEncoding(r.Header) {
		return authFileOwnershipMutation{}, errUnsupportedAuthFileContentEncoding
	}
	if isAuthFileWriteAuxPath {
		if r.Method != http.MethodPost {
			return authFileOwnershipMutation{}, nil
		}
		if r.Body != nil && r.Body != http.NoBody {
			if _, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes); err != nil {
				return authFileOwnershipMutation{}, err
			}
		}
		return authFileOwnershipMutation{lockAll: true}, nil
	}
	if path == "/v0/management/auth-files/fields" {
		if r.Method != http.MethodPatch {
			return authFileOwnershipMutation{}, nil
		}
		return readAuthFileFieldsMutation(r)
	}

	switch r.Method {
	case http.MethodPatch:
		return readJSONAuthFileOwnershipMutation(r, path == "/v0/management/auth-files/status")
	case http.MethodDelete:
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
			return authFileOwnershipMutation{}, errors.New("multiple physical auth file names are not allowed")
		}
		queryNames := normalizeFileNames(queryValues["name"])
		if len(headerPhysicalNames) == 1 || len(identities) > 0 {
			if r.Body != nil && r.Body != http.NoBody {
				raw, bodyErr := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
				if bodyErr != nil {
					return authFileOwnershipMutation{}, bodyErr
				}
				if len(bytes.TrimSpace(raw)) > 0 {
					return authFileOwnershipMutation{}, errors.New("auth file delete with physical name or identity header does not accept a request body")
				}
			}
		}
		if len(headerPhysicalNames) == 1 {
			if len(queryNames) != 1 {
				return authFileOwnershipMutation{}, errors.New("physical auth file name header requires a single delete selector")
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
		if len(identities) > 0 {
			if len(queryNames) != 1 {
				return authFileOwnershipMutation{}, errors.New("verified auth file delete requires a single delete selector")
			}
			return authFileOwnershipMutation{
				fileNames: queryNames,
				lockAll:   false,
				deleteMutation: &authFileDeleteMutation{
					selector:     queryNames[0],
					physicalName: queryNames[0],
					identities:   identities,
				},
			}, nil
		}
		if len(queryNames) > 0 {
			return authFileOwnershipMutation{
				fileNames: queryNames,
				lockAll:   true,
			}, nil
		}
		return readJSONAuthFileOwnershipMutation(r, false)
	case http.MethodPost:
		queryValues, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return authFileOwnershipMutation{}, errors.New("invalid auth file query parameters")
		}
		isMultipart, boundary, err := classifyAuthFileUpload(r)
		if err != nil {
			return authFileOwnershipMutation{}, err
		}
		var fileNames []string
		var uploadedContent []byte
		uploadedPartCount := 0
		if isMultipart {
			if len(queryValues["name"]) > 0 {
				return authFileOwnershipMutation{}, errors.New("multipart auth file upload does not accept name query parameter")
			}
			fileNames, uploadedContent, uploadedPartCount, err = readMultipartAuthFileUploads(r, boundary)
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
					if name := strings.TrimSpace(rawNames[0]); name != "" {
						normalized, nameErr := normalizeRawUploadAuthFileName(name)
						if nameErr != nil {
							return authFileOwnershipMutation{}, nameErr
						}
						fileNames = []string{normalized}
						uploadedPartCount = 1
					}
				}
			}
			if r.Body != nil && r.Body != http.NoBody {
				rawBody, bodyErr := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
				if bodyErr != nil {
					return authFileOwnershipMutation{}, bodyErr
				}
				uploadedContent = rawBody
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
			if len(fileNames) != 1 || uploadedPartCount != 1 {
				return authFileOwnershipMutation{}, errors.New("verified auth file write requires exactly one file")
			}
			if contentSHA256 == "" {
				return authFileOwnershipMutation{}, errors.New("verified auth file write content SHA-256 is required")
			}
			mutation.writeMutation = &authFileWriteMutation{
				physicalName:    fileNames[0],
				identities:      identities,
				contentSHA256:   contentSHA256,
				uploadedContent: uploadedContent,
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
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return authFileOwnershipMutation{}, errors.New("auth file fields mutation body is required")
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileFieldsRequestBytes)
	if err != nil {
		return authFileOwnershipMutation{}, err
	}
	selector, touchesDisabled, err := parseAuthFileFieldsRequest(raw)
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
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return authFileOwnershipMutation{}, nil
	}
	if !statusPath && trimmed[0] == '[' {
		var arr []string
		if err := decodeStrictSingleJSON(trimmed, &arr); err != nil {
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
	if err := decodeStrictSingleJSON(trimmed, &payload); err != nil {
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

func decodeStrictSingleJSON(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON token")
	}
	return nil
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
	for k := range payload {
		if strings.EqualFold(k, "name") && k != "name" {
			delete(payload, k)
		}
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
	r.Trailer = nil
	r.TransferEncoding = nil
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
	for k := range payload {
		if strings.EqualFold(k, "name") && k != "name" {
			delete(payload, k)
		}
	}
	payload["name"], _ = json.Marshal(selector)
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode auth file fields mutation: %w", err)
	}
	restoreRequestBody(r, rewritten)
	r.Trailer = nil
	r.TransferEncoding = nil
	return nil
}

// classifyAuthFileUpload classifies POST /v0/management/auth-files as either
// multipart form upload or raw body upload, matching CPA and Gin v1.10.1's
// c.ContentType() == "multipart/form-data" check and rejecting ambiguous or
// malformed multipart/boundary Content-Type headers before upstream dispatch.
func classifyAuthFileUpload(r *http.Request) (bool, string, error) {
	if r == nil {
		return false, "", nil
	}
	rawValues := headerValuesCaseInsensitive(r.Header, "Content-Type")
	if len(rawValues) > 1 {
		return false, "", errors.New("multiple Content-Type headers are not allowed")
	}
	rawCT := ""
	if len(rawValues) == 1 {
		rawCT = rawValues[0]
	}
	ginCT := ginContentTypeToken(rawCT)
	var mediaType string
	var params map[string]string
	var parseErr error
	if strings.TrimSpace(rawCT) != "" {
		mediaType, params, parseErr = mime.ParseMediaType(rawCT)
	}
	lowerRawCT := strings.ToLower(strings.TrimSpace(rawCT))
	looksMultipart := strings.EqualFold(mediaType, "multipart/form-data") ||
		strings.HasPrefix(lowerRawCT, "multipart/") ||
		(params != nil && params["boundary"] != "") ||
		strings.Contains(lowerRawCT, "boundary=")
	if !looksMultipart {
		return false, "", nil
	}
	boundary := ""
	if params != nil {
		boundary = params["boundary"]
	}
	if parseErr != nil || mediaType != "multipart/form-data" || ginCT != "multipart/form-data" || strings.TrimSpace(boundary) == "" {
		return false, "", errors.New("invalid multipart Content-Type header")
	}
	return true, boundary, nil
}

func ginContentTypeToken(rawCT string) string {
	for i := range len(rawCT) {
		if rawCT[i] == ' ' || rawCT[i] == ';' {
			return rawCT[:i]
		}
	}
	return rawCT
}

func readMultipartAuthFileUploads(r *http.Request, boundary string) ([]string, []byte, int, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return nil, nil, 0, errors.New("no files uploaded")
	}
	if strings.TrimSpace(boundary) == "" {
		return nil, nil, 0, errors.New("invalid multipart Content-Type header")
	}
	raw, err := readAndRestoreRequestBody(r, maxAuthFileMutationRequestBytes)
	if err != nil {
		return nil, nil, 0, err
	}
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	fileNames := make([]string, 0)
	var singleContent []byte
	partCount := 0
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, 0, err
		}
		formName := part.FormName()
		rawName := part.FileName()
		if formName == "" || rawName == "" {
			_ = part.Close()
			continue
		}
		baseName, nameErr := normalizeMultipartAuthFileName(rawName)
		if nameErr != nil {
			_ = part.Close()
			return nil, nil, 0, nameErr
		}
		partCount++
		if partCount == 1 {
			partBytes, readErr := io.ReadAll(part)
			_ = part.Close()
			if readErr != nil {
				return nil, nil, 0, readErr
			}
			singleContent = partBytes
		} else {
			_ = part.Close()
			singleContent = nil
		}
		fileNames = append(fileNames, baseName)
	}
	return normalizeFileNames(fileNames), singleContent, partCount, nil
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

func deleteRequestHeadersCaseInsensitive(header http.Header, names ...string) {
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

func clearRequestTrailers(r *http.Request) {
	if r == nil {
		return
	}
	r.Trailer = nil
	deleteRequestHeadersCaseInsensitive(r.Header, "Trailer")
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
				trimmed := strings.TrimSpace(token)
				if trimmed == "" || !strings.EqualFold(trimmed, "identity") {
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
		r.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
		deleteRequestHeadersCaseInsensitive(r.Header, "Transfer-Encoding", "Trailer")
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

func isJSONWhitespaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func trimPluginJSONWhitespaceAndBOM(raw []byte) []byte {
	start := 0
	for start < len(raw) && isJSONWhitespaceByte(raw[start]) {
		start++
	}
	if len(raw)-start >= 3 && raw[start] == 0xef && raw[start+1] == 0xbb && raw[start+2] == 0xbf {
		start += 3
		for start < len(raw) && isJSONWhitespaceByte(raw[start]) {
			start++
		}
	}
	end := len(raw)
	for end > start && isJSONWhitespaceByte(raw[end-1]) {
		end--
	}
	return raw[start:end]
}

func peekPluginManagementNonJSONBody(r *http.Request) ([]byte, bool, error) {
	const peekChunkSize = 512
	const maxConsecutiveEmptyReads = 100
	var peeked []byte
	buf := make([]byte, peekChunkSize)
	scanIdx := 0
	bomChecked := false
	eof := false
	foundNonWS := false
	var firstByte byte
	emptyReads := 0

	for !foundNonWS {
		for scanIdx < len(peeked) {
			b := peeked[scanIdx]
			if isJSONWhitespaceByte(b) {
				scanIdx++
				continue
			}
			if !bomChecked && b == 0xef {
				rem := len(peeked) - scanIdx
				if rem >= 2 && peeked[scanIdx+1] != 0xbb {
					bomChecked = true
					firstByte = b
					foundNonWS = true
					break
				}
				if rem < 3 {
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
		if int64(len(peeked)) > maxPluginManagementOriginBodyBytes {
			return nil, false, errPluginManagementBodyTooLarge
		}
		if eof {
			if errClose := r.Body.Close(); errClose != nil {
				return nil, false, errClose
			}
			restoreRequestBody(r, peeked)
			return nil, true, nil
		}
		remaining := int(maxPluginManagementOriginBodyBytes) + 1 - len(peeked)
		if remaining <= 0 {
			return nil, false, errPluginManagementBodyTooLarge
		}
		chunkSize := peekChunkSize
		if remaining < chunkSize {
			chunkSize = remaining
		}
		n, err := r.Body.Read(buf[:chunkSize])
		if n > 0 {
			emptyReads = 0
			peeked = append(peeked, buf[:n]...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				eof = true
				continue
			}
			return nil, false, err
		}
		if n == 0 {
			emptyReads++
			if emptyReads >= maxConsecutiveEmptyReads {
				return nil, false, io.ErrNoProgress
			}
		}
	}

	if firstByte != '{' {
		if eof {
			if errClose := r.Body.Close(); errClose != nil {
				return nil, false, errClose
			}
			restoreRequestBody(r, peeked)
		} else {
			clearRequestTrailers(r)
			origBody := r.Body
			r.Body = struct {
				io.Reader
				io.Closer
			}{
				Reader: io.MultiReader(bytes.NewReader(peeked), origBody),
				Closer: origBody,
			}
		}
		return nil, true, nil
	}

	if r.ContentLength > maxPluginManagementOriginBodyBytes || int64(len(peeked)) > maxPluginManagementOriginBodyBytes {
		return nil, false, errPluginManagementBodyTooLarge
	}
	if eof {
		if errClose := r.Body.Close(); errClose != nil {
			return nil, false, errClose
		}
		return peeked, false, nil
	}
	restLimit := maxPluginManagementOriginBodyBytes + 1 - int64(len(peeked))
	rest, readErr := io.ReadAll(io.LimitReader(r.Body, restLimit))
	if readErr != nil {
		return nil, false, readErr
	}
	raw := append(peeked, rest...)
	if int64(len(raw)) > maxPluginManagementOriginBodyBytes {
		return nil, false, errPluginManagementBodyTooLarge
	}
	if errClose := r.Body.Close(); errClose != nil {
		return nil, false, errClose
	}
	return raw, false, nil
}

func rewritePluginManagementOriginBody(r *http.Request, target *url.URL) error {
	if r == nil || target == nil || (r.URL != nil && IsCPAPluginResourcePath(r.URL.Path)) {
		return nil
	}
	if hasUnsupportedPluginContentEncoding(r.Header) {
		return errUnsupportedPluginContentEncoding
	}
	if r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		clearRequestTrailers(r)
		return nil
	}
	jsonCT := hasJSONContentType(r.Header)
	multipleCT := hasMultipleContentTypes(r.Header)

	var raw []byte
	if !jsonCT {
		var passthrough bool
		var err error
		raw, passthrough, err = peekPluginManagementNonJSONBody(r)
		if err != nil {
			return err
		}
		if passthrough {
			return nil
		}
	} else {
		if r.ContentLength > maxPluginManagementOriginBodyBytes {
			return errPluginManagementBodyTooLarge
		}
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, maxPluginManagementOriginBodyBytes+1))
		if err != nil {
			return err
		}
		if int64(len(raw)) > maxPluginManagementOriginBodyBytes {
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
		if jsonCT && multipleCT {
			return errors.New("ambiguous Content-Type headers with empty JSON body")
		}
		restoreRequestBody(r, raw)
		return nil
	}

	if trimmedNoBOM[0] != '{' {
		if jsonCT && !json.Valid(trimmedNoBOM) {
			if multipleCT {
				return errors.New("ambiguous Content-Type headers with invalid JSON body")
			}
			return errors.New("invalid JSON in plugin management request body")
		}
		restoreRequestBody(r, raw)
		return nil
	}

	var decoded map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmedNoBOM))
	if errDecode := dec.Decode(&decoded); errDecode != nil {
		if jsonCT && multipleCT {
			return errors.New("ambiguous Content-Type headers with invalid JSON body")
		}
		return errors.New("invalid JSON object in plugin management request body")
	}
	if _, errTok := dec.Token(); errTok != io.EOF {
		return errors.New("unexpected trailing data after JSON object")
	}

	var matchedKeys []string
	for k := range decoded {
		if strings.EqualFold(k, managementOriginJSONField) {
			matchedKeys = append(matchedKeys, k)
		}
	}
	if len(matchedKeys) == 0 {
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
	for _, k := range matchedKeys {
		delete(decoded, k)
	}
	decoded[managementOriginJSONField] = encodedOrigin
	next, errMarshal := json.Marshal(decoded)
	if errMarshal != nil {
		restoreRequestBody(r, raw)
		return errMarshal
	}
	restoreRequestBody(r, next)
	return nil
}

func isJSONContentType(value string) bool {
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(value, ";")[0]))
	return contentType == "application/json" || strings.HasSuffix(contentType, "+json")
}

func (s *Service) ProxyModelList(w http.ResponseWriter, r *http.Request, writeError func(http.ResponseWriter, int, error), methodNotAllowed func(http.ResponseWriter)) {
	writeError = wrapWriteErrorClosingUnreadBody(r, writeError)
	methodNotAllowed = wrapMethodNotAllowedClosingUnreadBody(r, methodNotAllowed)
	if !IsCanonicalProxyRequest(r) || !isModelListPath(r.URL.Path) {
		rejectNonCanonicalRequest(w, r, writeError, errors.New("model list proxy path must be /v1/models"))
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
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		req.Host = target.Host
		req.Trailer = nil
		sanitizeUpstreamProxyHeaders(req.Header, false)
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		if response == nil || response.StatusCode < http.StatusOK {
			return errUnexpectedUpstreamInformationalResponse
		}
		stripUpstreamCORSHeaders(response.Header)
		clearUpstreamResponseTrailers(response)
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		writeError(w, http.StatusBadGateway, err)
	}
	proxy.ServeHTTP(newNoInformationalResponseWriter(w), sanitizeInboundProxyRequest(r))
}

func isModelListPath(path string) bool {
	cleaned := strings.TrimRight(path, "/")
	return cleaned == "/v1/models" || cleaned == "/models"
}

func isManagementPath(path string) bool {
	if isStrictManagementPath(path) {
		return true
	}
	return IsCPAPluginResourcePath(path)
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
	if head == "" {
		return false
	}
	return !isCPABuiltinManagementHead(head, rest)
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
	if !isCanonicalDecodedProxyPath(requestPath) {
		return "", false
	}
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
// of the eight allowlisted upstream provider family endpoints.
func IsCPAV8APIKeysConfigPath(requestPath string) bool {
	if !isCanonicalDecodedProxyPath(requestPath) || strings.HasSuffix(requestPath, "/") {
		return false
	}
	if requestPath == cpaV8APIKeysConfigPath {
		return true
	}
	_, ok := IsCPAV8APIKeysFamilyPath(requestPath)
	return ok
}

func (s *Service) resolveSetup(ctx context.Context) (store.Setup, bool, error) {
	return s.managerConfigService.ResolveSetup(ctx)
}
