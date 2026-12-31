package cpaidentityinventory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identityinventory"
	identitystore "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
)

var (
	// ErrMalformedAPIKeysResponse indicates that the CPA api-keys response does not match the expected schema.
	ErrMalformedAPIKeysResponse = errors.New("malformed CPA api-keys response")

	// ErrIncompleteCredentialInventory indicates that the CPA auth-files response contains items missing a trusted Auth.ID.
	ErrIncompleteCredentialInventory = errors.New("incomplete CPA credential inventory: missing trusted Auth.ID")

	// ErrResponseTooLarge indicates that the CPA response exceeds the maximum allowed size.
	ErrResponseTooLarge = cpaauthfiles.ErrResponseTooLarge
)

const (
	// CPA v8 exposes the client API key list at /v8/management/config/access/api-keys
	// as a direct JSON string array. The legacy v0 endpoint wraps the same list in
	// an {"api-keys": [...]} object and is only used when a CPA that predates the
	// v8 route answers 404/405.
	apiKeysV8Path     = "/v8/management/config/access/api-keys"
	apiKeysLegacyPath = "/v0/management/api-keys"
	defaultTimeout    = 30 * time.Second
	maxAPIKeysBytes   = 4 * 1024 * 1024
)

type client struct {
	httpClient       *http.Client
	authFilesClient  *cpaauthfiles.Client
	timeout          time.Duration
	maxResponseBytes int64
}

// newDefaultHTTPClient returns a bounded, redirect-refusing HTTP client for
// outbound CPA management requests. Redirects are never followed because the
// Authorization header carries the CPA management key.
func newDefaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// New creates a new CPA identity inventory client.
func New(httpClient *http.Client, authFilesClient *cpaauthfiles.Client) identityinventory.Client {
	if httpClient == nil {
		httpClient = newDefaultHTTPClient()
	}
	if authFilesClient == nil {
		authFilesClient = cpaauthfiles.New(httpClient)
	}
	return &client{
		httpClient:       httpClient,
		authFilesClient:  authFilesClient,
		timeout:          defaultTimeout,
		maxResponseBytes: maxAPIKeysBytes,
	}
}

// FetchAPIKeys fetches top-level API keys from GET /v8/management/config/access/api-keys
// (falling back to GET /v0/management/api-keys only when the v8 route answers 404/405).
// Raw keys are trimmed, hashed with SHA-256, deduplicated, and returned as safe hashes only.
// Raw keys never cross this function's boundary.
func (c *client) FetchAPIKeys(ctx context.Context, baseURL string, managementKey string) ([]identityinventory.APIKeyObservation, error) {
	rawKeys, err := c.fetchRawAPIKeys(ctx, baseURL, managementKey)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(rawKeys))
	result := make([]identityinventory.APIKeyObservation, 0, len(rawKeys))
	for _, keyStr := range rawKeys {
		normalized := strings.TrimSpace(keyStr)
		if normalized == "" {
			continue
		}
		hash := normalizedHash(normalized)
		if _, already := seen[hash]; already {
			continue
		}
		seen[hash] = struct{}{}
		result = append(result, identityinventory.APIKeyObservation{KeyHash: hash})
	}
	return result, nil
}

func normalizedHash(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// FetchMutationEvidence is the only secret-bearing exact-match evidence
// boundary for explicit API-key mutation. It returns counts and hashes only.
func FetchMutationEvidence(ctx context.Context, baseURL, managementKey, oldRaw, newRaw string) (identitystore.APIKeyMutationEvidence, error) {
	c := &client{httpClient: newDefaultHTTPClient(), timeout: defaultTimeout, maxResponseBytes: maxAPIKeysBytes}
	rawKeys, err := c.fetchRawAPIKeys(ctx, baseURL, managementKey)
	if err != nil {
		return identitystore.APIKeyMutationEvidence{}, err
	}
	evidence := identitystore.APIKeyMutationEvidence{OldHash: normalizedHash(oldRaw)}
	if newRaw != "" {
		evidence.NewHash = normalizedHash(newRaw)
	}
	for _, configured := range rawKeys {
		if configured == oldRaw {
			evidence.ExactOldCount++
		}
		hash := normalizedHash(configured)
		if hash == evidence.OldHash {
			evidence.NormalizedOldCount++
		}
		if evidence.NewHash != "" && hash == evidence.NewHash {
			evidence.NormalizedNewCount++
		}
	}
	return evidence, nil
}

func (c *client) fetchRawAPIKeys(ctx context.Context, baseURL string, managementKey string) ([]string, error) {
	base := cpa.NormalizeBaseURL(baseURL)

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	rawKeys, err := c.fetchRawAPIKeysAt(reqCtx, base, apiKeysV8Path, managementKey)
	if err == nil {
		return rawKeys, nil
	}
	if !errors.Is(err, errLegacyAPIKeysFallback) {
		return nil, err
	}
	// A 404/405 from the v8 route identifies a CPA that predates it; only that
	// answer is retried once on the legacy path. Authentication refusals and
	// server errors stay terminal.
	return c.fetchRawAPIKeysAt(reqCtx, base, apiKeysLegacyPath, managementKey)
}

var errLegacyAPIKeysFallback = errors.New("v8 api-keys route absent")

const configV8Path = "/v8/management/config"

func (c *client) fetchRawAPIKeysAt(ctx context.Context, base, path, managementKey string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
		if path == apiKeysV8Path {
			if res.StatusCode == http.StatusNotFound {
				errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
				if isV8ConfigLeafNotFound(errBody) {
					return c.corroborateOmittedAPIKeysFromV8Config(ctx, base, managementKey)
				}
			}
			return nil, fmt.Errorf("%w: GET %s: HTTP %d", errLegacyAPIKeysFallback, path, res.StatusCode)
		}
		return nil, fmt.Errorf("GET %s: HTTP %d", path, res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: HTTP %d", path, res.StatusCode)
	}
	limit := c.maxResponseBytes
	if limit <= 0 {
		limit = maxAPIKeysBytes
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: read response: %w", path, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("GET %s: %w: api-keys response exceeds %d bytes", path, ErrResponseTooLarge, limit)
	}

	var rawKeys []string
	if path == apiKeysV8Path {
		rawKeys, err = decodeStrictAPIKeysV8Response(bytes.NewReader(body))
	} else {
		rawKeys, err = decodeStrictAPIKeysResponse(bytes.NewReader(body))
	}
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	return rawKeys, nil
}

func (c *client) corroborateOmittedAPIKeysFromV8Config(ctx context.Context, base, managementKey string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+configV8Path, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", configV8Path, err)
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", configV8Path, err)
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
		return nil, fmt.Errorf("%w: GET %s: HTTP %d", errLegacyAPIKeysFallback, configV8Path, res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: HTTP %d", configV8Path, res.StatusCode)
	}
	if hasPreV8CPAVersionHeader(res) {
		return nil, fmt.Errorf("GET %s: %w: pre-v8 CPA version header", configV8Path, ErrMalformedAPIKeysResponse)
	}

	limit := c.maxResponseBytes
	if limit <= 0 {
		limit = maxAPIKeysBytes
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: read response: %w", configV8Path, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("GET %s: %w: config response exceeds %d bytes", configV8Path, ErrResponseTooLarge, limit)
	}

	rawKeys, err := decodeAPIKeysFromV8Config(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", configV8Path, err)
	}
	return rawKeys, nil
}

func isV8ConfigLeafNotFound(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return false
	}
	errMsg, ok := payload["error"].(string)
	return ok && strings.TrimSpace(errMsg) == "not_found"
}

func hasPreV8CPAVersionHeader(res *http.Response) bool {
	if res == nil {
		return false
	}
	for _, headerName := range []string{"X-CPA-Version", "X-Server-Version"} {
		raw := strings.TrimSpace(res.Header.Get(headerName))
		if raw == "" {
			continue
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "v"), "V")
		dot := strings.IndexByte(trimmed, '.')
		if dot <= 0 {
			continue
		}
		major, err := strconv.Atoi(trimmed[:dot])
		if err == nil {
			return major < 8
		}
	}
	return false
}

// hasExactV8ConfigVersion reports whether a decoded v8 management config
// carries the exact integer "config-version": 8 marker. Missing, null, string,
// fractional, boolean, or foreign-version values fail closed.
func hasExactV8ConfigVersion(root map[string]any) bool {
	value, ok := root["config-version"]
	if !ok {
		return false
	}
	num, ok := value.(json.Number)
	if !ok {
		return false
	}
	version, err := num.Int64()
	return err == nil && version == 8
}

func decodeAPIKeysFromV8Config(r io.Reader) ([]string, error) {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()

	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %v", ErrMalformedAPIKeysResponse, err)
	}
	if root == nil {
		return nil, fmt.Errorf("%w: config object is null", ErrMalformedAPIKeysResponse)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing data", ErrMalformedAPIKeysResponse)
	}
	if _, hasErr := root["error"]; hasErr {
		return nil, fmt.Errorf("%w: unexpected error payload in config response", ErrMalformedAPIKeysResponse)
	}
	if !hasExactV8ConfigVersion(root) {
		return nil, fmt.Errorf("%w: missing or unsupported config-version", ErrMalformedAPIKeysResponse)
	}
	accessRaw, hasAccess := root["access"]
	if !hasAccess || accessRaw == nil {
		return []string{}, nil
	}
	accessMap, ok := accessRaw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: invalid access config object", ErrMalformedAPIKeysResponse)
	}
	keysRaw, hasKeys := accessMap["api-keys"]
	if !hasKeys || keysRaw == nil {
		return []string{}, nil
	}
	items, ok := keysRaw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected string array for access.api-keys", ErrMalformedAPIKeysResponse)
	}
	rawKeys := make([]string, 0, len(items))
	for _, item := range items {
		keyStr, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%w: expected string item in access.api-keys", ErrMalformedAPIKeysResponse)
		}
		rawKeys = append(rawKeys, keyStr)
	}
	return rawKeys, nil
}

// decodeStrictAPIKeysV8Response strictly decodes an authoritative CPA
// /v8/management/config/access/api-keys response. The v8 route returns the
// configured key list as a direct JSON string array and `null` when the list is
// unconfigured. Array items must be strings; wrong types, trailing data or a
// non-array shape fail closed with ErrMalformedAPIKeysResponse.
func decodeStrictAPIKeysV8Response(r io.Reader) ([]string, error) {
	decoder := json.NewDecoder(r)

	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %v", ErrMalformedAPIKeysResponse, err)
	}
	if token == nil {
		// `null` is the v8 answer for an unconfigured key list.
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: unexpected trailing data", ErrMalformedAPIKeysResponse)
		}
		return []string{}, nil
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '[' {
		if delim == '{' {
			// A wrapped {"api-keys": [...]} object is also a valid CPA answer;
			// delegate to the strict object decoder, which enforces the same
			// authority-field and item rules.
			return decodeStrictAPIKeysObject(decoder)
		}
		return nil, fmt.Errorf("%w: expected JSON array root, got %T", ErrMalformedAPIKeysResponse, token)
	}

	rawKeys := make([]string, 0)
	index := 0
	for decoder.More() {
		var rawItem any
		if err := decoder.Decode(&rawItem); err != nil {
			return nil, fmt.Errorf("%w: decode item at index %d: %v", ErrMalformedAPIKeysResponse, index, err)
		}
		keyStr, ok := rawItem.(string)
		if !ok {
			return nil, fmt.Errorf("%w: item at index %d is not a string (type %T)", ErrMalformedAPIKeysResponse, index, rawItem)
		}
		rawKeys = append(rawKeys, keyStr)
		index++
	}

	endToken, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedAPIKeysResponse, err)
	}
	if endDelim, ok := endToken.(json.Delim); !ok || endDelim != ']' {
		return nil, fmt.Errorf("%w: expected array end ']'", ErrMalformedAPIKeysResponse)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing data", ErrMalformedAPIKeysResponse)
	}

	return rawKeys, nil
}

// decodeStrictAPIKeysResponse strictly decodes an authoritative legacy CPA
// /v0/management/api-keys response.
// Root must be a single JSON object.
// Authority field "api-keys" must appear exactly once and be a JSON array of strings.
// Unknown root-level fields are parsed and discarded.
// Duplicate authority field, wrong types, trailing data or incomplete payloads fail closed with ErrMalformedAPIKeysResponse.
func decodeStrictAPIKeysResponse(r io.Reader) ([]string, error) {
	decoder := json.NewDecoder(r)

	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JSON object: %v", ErrMalformedAPIKeysResponse, err)
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("%w: invalid JSON object: expected JSON object root, got %T", ErrMalformedAPIKeysResponse, token)
	}
	return decodeStrictAPIKeysObject(decoder)
}

// decodeStrictAPIKeysObject decodes the remainder of a {"api-keys": [...]}
// object after its opening brace has already been consumed.
func decodeStrictAPIKeysObject(decoder *json.Decoder) ([]string, error) {
	hasAPIKeys := false
	var rawKeys []string

	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrMalformedAPIKeysResponse, err)
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, fmt.Errorf("%w: expected object key", ErrMalformedAPIKeysResponse)
		}

		if key == "api-keys" {
			if hasAPIKeys {
				return nil, fmt.Errorf("%w: duplicate 'api-keys' field", ErrMalformedAPIKeysResponse)
			}
			hasAPIKeys = true

			valToken, err := decoder.Token()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrMalformedAPIKeysResponse, err)
			}
			if valToken == nil {
				return nil, fmt.Errorf("%w: 'api-keys' is null", ErrMalformedAPIKeysResponse)
			}
			arrayDelim, ok := valToken.(json.Delim)
			if !ok || arrayDelim != '[' {
				return nil, fmt.Errorf("%w: 'api-keys' must be a JSON array, got %T", ErrMalformedAPIKeysResponse, valToken)
			}

			rawKeys = make([]string, 0)
			index := 0
			for decoder.More() {
				var rawItem any
				if err := decoder.Decode(&rawItem); err != nil {
					return nil, fmt.Errorf("%w: decode item at index %d: %v", ErrMalformedAPIKeysResponse, index, err)
				}
				keyStr, ok := rawItem.(string)
				if !ok {
					return nil, fmt.Errorf("%w: item at index %d is not a string (type %T)", ErrMalformedAPIKeysResponse, index, rawItem)
				}
				rawKeys = append(rawKeys, keyStr)
				index++
			}

			endArrayToken, err := decoder.Token()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrMalformedAPIKeysResponse, err)
			}
			if endDelim, ok := endArrayToken.(json.Delim); !ok || endDelim != ']' {
				return nil, fmt.Errorf("%w: expected array end ']'", ErrMalformedAPIKeysResponse)
			}
		} else {
			var discard any
			if err := decoder.Decode(&discard); err != nil {
				return nil, fmt.Errorf("%w: decode field %q: %v", ErrMalformedAPIKeysResponse, key, err)
			}
		}
	}

	endObjectToken, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedAPIKeysResponse, err)
	}
	if endDelim, ok := endObjectToken.(json.Delim); !ok || endDelim != '}' {
		return nil, fmt.Errorf("%w: expected object end '}'", ErrMalformedAPIKeysResponse)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing data", ErrMalformedAPIKeysResponse)
	}

	if !hasAPIKeys {
		return nil, fmt.Errorf("%w: missing 'api-keys' field", ErrMalformedAPIKeysResponse)
	}

	return rawKeys, nil
}

// FetchCredentials fetches supported credentials from CPA using cpaauthfiles.Client.
// Filters out runtime_only credentials.
// If any non-runtime-only item lacks a trusted Auth.ID, fails closed with ErrIncompleteCredentialInventory.
func (c *client) FetchCredentials(ctx context.Context, baseURL string, managementKey string) ([]identityinventory.CredentialObservation, error) {
	files, err := c.authFilesClient.FetchStrictInventory(ctx, baseURL, managementKey)
	if err != nil {
		return nil, fmt.Errorf("fetch auth-files: %w", err)
	}

	result := make([]identityinventory.CredentialObservation, 0, len(files))
	seenAuthIDs := make(map[string]struct{}, len(files))

	for _, file := range files {
		// Rule 7: runtime_only / plugin virtual must be excluded from 02A
		if file.RuntimeOnly {
			continue
		}

		authID := strings.TrimSpace(file.ID)
		// Rule 8: disk-only / no Auth.ID fail closed
		if authID == "" {
			return nil, fmt.Errorf("%w: credential %q has empty Auth.ID", ErrIncompleteCredentialInventory, file.Name)
		}

		// Deduplicate if identical Auth.ID appears multiple times
		if _, already := seenAuthIDs[authID]; already {
			continue
		}
		seenAuthIDs[authID] = struct{}{}

		result = append(result, identityinventory.CredentialObservation{
			SourceAuthID:      authID,
			AuthIndex:         file.AuthIndex,
			Provider:          file.Provider,
			PhysicalName:      file.Name,
			AccountSnapshot:   file.AccountSnapshot,
			AccountIDSnapshot: file.AccountID,
			Disabled:          file.Disabled,
		})
	}

	return result, nil
}
