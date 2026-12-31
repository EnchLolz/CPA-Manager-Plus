package freshadopt

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type credentialMatchKind int

const (
	credentialMatchMismatch credentialMatchKind = iota
	credentialMatchExact
	credentialMatchRefreshed
	credentialMatchIdentityConflict
	credentialMatchRefreshTokenDiverged
)

type credentialMatchResult struct {
	Kind                credentialMatchKind
	Provider            string
	RefreshTokenRotated bool
}

type jwtIdentityClaims struct {
	Valid            bool
	Sub              string
	Email            string
	ChatGPTAccountID string
}

// matchCredentialDocument checks bounded CPA v8 refresh shapes, not provider
// authenticity. A pre-existing document must retain the source refresh secret.
// Rotated secrets require this run's acknowledged upload to a previously absent
// filename on the authenticated destination. Account fields and parsed JWT claims
// only reject contradictions; they never establish that provenance themselves.
func matchCredentialDocument(sourceBytes, destinationBytes []byte, allowTargetDisabled, acknowledgedUpload bool) credentialMatchResult {
	if bytes.Equal(sourceBytes, destinationBytes) {
		return credentialMatchResult{Kind: credentialMatchExact}
	}
	src, ok := decodeSingleCredentialObject(sourceBytes)
	if !ok {
		return credentialMatchResult{Kind: credentialMatchMismatch}
	}
	dst, ok := decodeSingleCredentialObject(destinationBytes)
	if !ok {
		return credentialMatchResult{Kind: credentialMatchMismatch}
	}

	aliasConflict := hasMetadataAliasConflict(src, dst)
	reconcileCPAV8MetadataAliases(src, dst)
	disabledOK := reconcileCPAV8DisabledField(src, dst, allowTargetDisabled)
	reconcileCPAV8ProviderDefaults(src, dst)

	srcType := normalizedLowerStringField(src, "type")
	dstType := normalizedLowerStringField(dst, "type")
	provider := canonicalOAuthProvider(srcType)

	if disabledOK && !aliasConflict && equalConfigValue(src, dst) {
		return credentialMatchResult{
			Kind:     credentialMatchExact,
			Provider: provider,
		}
	}

	// CPA v8's async Antigravity capability probe can persist
	// antigravity_capability_hints (or JSON null on strict AICode denial)
	// immediately after upload without performing an OAuth token refresh.
	// Accept hints-only evolution as credentialMatchExact when every other
	// field is strictly unchanged so read-back, post-disable read-back, and
	// retry/resume all pass without falsely counting an OAuth token refresh.
	if disabledOK && !aliasConflict &&
		provider == "antigravity" &&
		srcType != "" &&
		dstType == srcType &&
		!isAPIKeyAuthKind(src) &&
		!isAPIKeyAuthKind(dst) &&
		equalCredentialMapExcept(src, dst, antigravityCapabilityHintsKey) &&
		validateAntigravityCapabilityHints(src, dst) {
		return credentialMatchResult{
			Kind:     credentialMatchExact,
			Provider: provider,
		}
	}

	// Step 4: Provider type mismatch is an explicit identity conflict.
	if srcType != "" && dstType != "" && srcType != dstType {
		return credentialMatchResult{
			Kind:     credentialMatchIdentityConflict,
			Provider: provider,
		}
	}

	// Step 5: Identity anchor conflict check across any credential that carries
	// explicit identity fields or parseable JWT id_token claims.
	srcJWT := parseJWTIdentityClaims(trimmedStringField(src, "id_token"))
	dstJWT := parseJWTIdentityClaims(trimmedStringField(dst, "id_token"))
	if hasIdentityAnchorConflict(src, dst, srcJWT, dstJWT) {
		return credentialMatchResult{
			Kind:     credentialMatchIdentityConflict,
			Provider: provider,
		}
	}

	// CPA v8 (including pinned v8.1.29) refreshes Codex SIWC independently from
	// the top-level OAuth session. Validate both partitions, including nested rotation.
	nestedRotated := false
	if provider == "codex" && !equalConfigValue(src["siwc"], dst["siwc"]) {
		srcSIWC, srcOK := src["siwc"].(map[string]any)
		dstSIWC, dstOK := dst["siwc"].(map[string]any)
		if !srcOK || !dstOK {
			return credentialMatchResult{Kind: credentialMatchMismatch, Provider: provider}
		}
		s, d := trimmedStringField(srcSIWC, "refresh_token"), trimmedStringField(dstSIWC, "refresh_token")
		nestedRotated = s != "" && d != "" && s != d
		if nestedRotated && !acknowledgedUpload {
			return credentialMatchResult{Kind: credentialMatchRefreshTokenDiverged, Provider: provider, RefreshTokenRotated: true}
		}
		if !validateCodexSIWCRefresh(srcSIWC, dstSIWC, srcJWT, dstJWT) {
			return credentialMatchResult{Kind: credentialMatchMismatch, Provider: provider}
		}
		delete(src, "siwc")
		delete(dst, "siwc")
		if disabledOK && !aliasConflict && equalConfigValue(src, dst) {
			return credentialMatchResult{Kind: credentialMatchRefreshed, Provider: provider, RefreshTokenRotated: nestedRotated}
		}
	}
	srcRT := trimmedStringField(src, "refresh_token")
	dstRT := trimmedStringField(dst, "refresh_token")

	// Step 6: Provider-aware OAuth refresh evolution check.
	if disabledOK && !aliasConflict &&
		provider != "" &&
		srcType != "" &&
		dstType == srcType &&
		!isAPIKeyAuthKind(src) &&
		!isAPIKeyAuthKind(dst) &&
		srcRT != "" &&
		dstRT != "" {
		if (srcRT == dstRT || acknowledgedUpload) && validateProviderRefresh(provider, srcType, src, dst, srcJWT, dstJWT, srcRT, dstRT, acknowledgedUpload) {
			return credentialMatchResult{
				Kind:                credentialMatchRefreshed,
				Provider:            provider,
				RefreshTokenRotated: dstRT != srcRT || nestedRotated,
			}
		}
	}

	// Step 7: Protect live rotated refresh tokens on pre-upload checks.
	if srcRT != "" && dstRT != "" && dstRT != srcRT {
		return credentialMatchResult{
			Kind:                credentialMatchRefreshTokenDiverged,
			Provider:            provider,
			RefreshTokenRotated: true,
		}
	}

	return credentialMatchResult{
		Kind:     credentialMatchMismatch,
		Provider: provider,
	}
}

// validateCodexSIWCRefresh follows CodexSIWCTokenData.ToMap, requestSIWCToken
// and CredentialRefreshPatch in CPA v8.1.29. Scope and client/device bindings
// remain exact; session token/timing fields, earliest_refresh_at renewal
// windows, and derived scopes slices may evolve within CPA v8.1.29 bounds.
func validateCodexSIWCRefresh(src, dst map[string]any, outerSrc, outerDst jwtIdentityClaims) bool {
	for _, key := range []string{"access_token", "refresh_token", "client_id", "scope"} {
		if trimmedStringField(src, key) == "" || trimmedStringField(dst, key) == "" {
			return false
		}
	}
	dstScopes := strings.Fields(trimmedStringField(dst, "scope"))
	if !containsString(dstScopes, "chatgpt.tokens.use.direct") {
		return false
	}
	if !validateCodexSIWCScopesField(src, dst, strings.Fields(trimmedStringField(src, "scope")), dstScopes) {
		return false
	}
	if !validateCodexSIWCEarliestRefreshAt(src) || !validateCodexSIWCEarliestRefreshAt(dst) {
		return false
	}
	srcJWT := parseJWTIdentityClaims(trimmedStringField(src, "id_token"))
	dstJWT := parseJWTIdentityClaims(trimmedStringField(dst, "id_token"))
	if hasIdentityAnchorConflict(src, dst, srcJWT, dstJWT) ||
		hasIdentityAnchorConflict(nil, nil, outerSrc, srcJWT) ||
		hasIdentityAnchorConflict(nil, nil, outerDst, dstJWT) {
		return false
	}
	if !validateCodexIDToken(src, dst, srcJWT, dstJWT) {
		return false
	}
	advanced := false
	for _, key := range []string{"expired", "last_refresh", "expires_at"} {
		ok, newer := checkRFC3339Field(src, dst, key)
		if !ok {
			return false
		}
		advanced = advanced || newer
	}
	if !advanced || trimmedStringField(dst, "expired") == "" || trimmedStringField(dst, "last_refresh") == "" {
		return false
	}
	allowed := map[string]bool{
		"access_token":        true,
		"refresh_token":       true,
		"id_token":            true,
		"expired":             true,
		"expires_at":          true,
		"earliest_refresh_at": true,
		"last_refresh":        true,
		"scopes":              true,
	}
	for key, value := range src {
		if !allowed[key] {
			if target, ok := dst[key]; !ok || !equalConfigValue(value, target) {
				return false
			}
		}
	}
	for key, value := range dst {
		if !allowed[key] {
			if source, ok := src[key]; !ok || !equalConfigValue(source, value) {
				return false
			}
		}
	}
	return true
}

func validateCodexSIWCScopesField(src, dst map[string]any, srcExpected, dstExpected []string) bool {
	srcRaw, hasSrc := src["scopes"]
	dstRaw, hasDst := dst["scopes"]
	if hasSrc {
		if !matchesStringList(srcRaw, srcExpected) || !hasDst {
			return false
		}
	}
	if hasDst && !matchesStringList(dstRaw, dstExpected) {
		return false
	}
	return true
}

func matchesStringList(raw any, expected []string) bool {
	switch typed := raw.(type) {
	case []string:
		if len(typed) != len(expected) {
			return false
		}
		for i := range typed {
			if typed[i] != expected[i] {
				return false
			}
		}
		return true
	case []any:
		if len(typed) != len(expected) {
			return false
		}
		for i := range typed {
			s, ok := typed[i].(string)
			if !ok || s != expected[i] {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// validateCodexSIWCEarliestRefreshAt validates Codex SIWC earliest_refresh_at
// against CPA v8.1.29 serialization and parseTimeValue conventions. CPA ToMap
// omits nil values and CredentialRefreshPatch deletes cleared fields, so raw
// JSON null is rejected rather than treated as an absent field.
func validateCodexSIWCEarliestRefreshAt(obj map[string]any) bool {
	raw, exists := obj["earliest_refresh_at"]
	if !exists {
		return true
	}
	switch typed := raw.(type) {
	case json.Number:
		n, err := typed.Int64()
		return err == nil && n > 0
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" || trimmed != typed {
			return false
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
		} {
			if ts, err := time.Parse(layout, trimmed); err == nil && !ts.IsZero() {
				return true
			}
		}
		if trimmed[0] >= '0' && trimmed[0] <= '9' {
			n, err := strconv.ParseInt(trimmed, 10, 64)
			return err == nil && n > 0
		}
		return false
	case float64:
		return typed > 0 && !math.IsInf(typed, 0) && !math.IsNaN(typed) && typed == math.Trunc(typed) && typed <= math.MaxInt64
	case int64:
		return typed > 0
	case int:
		return typed > 0
	default:
		return false
	}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func canonicalOAuthProvider(providerType string) string {
	switch strings.ToLower(strings.TrimSpace(providerType)) {
	case "codex":
		return "codex"
	case "claude":
		return "claude"
	case "antigravity":
		return "antigravity"
	case "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		return "kimi"
	case "xai":
		return "xai"
	default:
		return ""
	}
}

func hasMetadataAliasConflict(src, dst map[string]any) bool {
	for _, pair := range cpaV8CredentialMetadataKeyAliases {
		legacyKey, canonicalKey := pair[0], pair[1]
		legacyVal, hasSrcLegacy := src[legacyKey]
		canonicalVal, hasSrcCanonical := src[canonicalKey]
		_, hasDstLegacy := dst[legacyKey]
		if hasSrcLegacy && hasSrcCanonical && !hasDstLegacy && !equalConfigValue(legacyVal, canonicalVal) {
			return true
		}
	}
	return false
}

func normalizedLowerStringField(obj map[string]any, key string) string {
	raw, ok := obj[key].(string)
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func trimmedStringField(obj map[string]any, key string) string {
	raw, ok := obj[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(raw)
}

func isAPIKeyAuthKind(obj map[string]any) bool {
	return normalizedLowerStringField(obj, "auth_kind") == "apikey"
}

func hasIdentityAnchorConflict(src, dst map[string]any, srcJWT, dstJWT jwtIdentityClaims) bool {
	exactAnchors := []string{
		"account_id",
		"account_uuid",
		"organization_uuid",
		"organization_name",
		"sub",
		"device_id",
		"project_id",
		"token_endpoint",
	}
	for _, key := range exactAnchors {
		s := trimmedStringField(src, key)
		d := trimmedStringField(dst, key)
		if s != "" && d != "" && s != d {
			return true
		}
	}
	caseInsensitiveAnchors := []string{
		"email",
		"domain",
	}
	for _, key := range caseInsensitiveAnchors {
		s := trimmedStringField(src, key)
		d := trimmedStringField(dst, key)
		if s != "" && d != "" && !strings.EqualFold(s, d) {
			return true
		}
	}
	// Service-account identities are nested; neither a matching provider name nor
	// an absent top-level email permits replacing another service account.
	if srcSA, ok := src["service_account"].(map[string]any); ok {
		if dstSA, ok := dst["service_account"].(map[string]any); ok {
			for _, key := range []string{"client_email", "project_id", "private_key_id"} {
				s, d := trimmedStringField(srcSA, key), trimmedStringField(dstSA, key)
				if s != "" && d != "" && s != d {
					return true
				}
			}
		}
	}

	// JWT claim vs JWT claim conflicts.
	if srcJWT.Valid && dstJWT.Valid {
		if srcJWT.Sub != "" && dstJWT.Sub != "" && srcJWT.Sub != dstJWT.Sub {
			return true
		}
		if srcJWT.ChatGPTAccountID != "" && dstJWT.ChatGPTAccountID != "" && srcJWT.ChatGPTAccountID != dstJWT.ChatGPTAccountID {
			return true
		}
		if srcJWT.Email != "" && dstJWT.Email != "" && !strings.EqualFold(srcJWT.Email, dstJWT.Email) {
			return true
		}
	}

	// Cross-check top-level identity fields against JWT claims across source and destination.
	srcEmail := trimmedStringField(src, "email")
	dstEmail := trimmedStringField(dst, "email")
	srcAccountID := trimmedStringField(src, "account_id")
	dstAccountID := trimmedStringField(dst, "account_id")
	srcSub := trimmedStringField(src, "sub")
	dstSub := trimmedStringField(dst, "sub")

	if srcEmail != "" && dstJWT.Valid && dstJWT.Email != "" && !strings.EqualFold(srcEmail, dstJWT.Email) {
		return true
	}
	if dstEmail != "" && srcJWT.Valid && srcJWT.Email != "" && !strings.EqualFold(dstEmail, srcJWT.Email) {
		return true
	}
	if srcAccountID != "" && dstJWT.Valid && dstJWT.ChatGPTAccountID != "" && srcAccountID != dstJWT.ChatGPTAccountID {
		return true
	}
	if dstAccountID != "" && srcJWT.Valid && srcJWT.ChatGPTAccountID != "" && dstAccountID != srcJWT.ChatGPTAccountID {
		return true
	}
	if srcSub != "" && dstJWT.Valid && dstJWT.Sub != "" && srcSub != dstJWT.Sub {
		return true
	}
	if dstSub != "" && srcJWT.Valid && srcJWT.Sub != "" && dstSub != srcJWT.Sub {
		return true
	}

	return false
}

func parseJWTIdentityClaims(token string) jwtIdentityClaims {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return jwtIdentityClaims{}
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return jwtIdentityClaims{}
	}

	headerBytes, err := decodeBase64URL(parts[0])
	if err != nil {
		return jwtIdentityClaims{}
	}
	header, ok := decodeSingleCredentialObject(headerBytes)
	if !ok || trimmedStringField(header, "alg") == "" || strings.EqualFold(trimmedStringField(header, "alg"), "none") {
		return jwtIdentityClaims{}
	}
	// Structural validation is deliberately not signature verification.
	if signature, err := base64.RawURLEncoding.DecodeString(parts[2]); err != nil || len(signature) == 0 {
		return jwtIdentityClaims{}
	}

	payloadBytes, err := decodeBase64URL(parts[1])
	if err != nil {
		return jwtIdentityClaims{}
	}
	payload, ok := decodeSingleCredentialObject(payloadBytes)
	if !ok {
		return jwtIdentityClaims{}
	}

	claims := jwtIdentityClaims{
		Valid: true,
		Sub:   trimmedStringField(payload, "sub"),
		Email: trimmedStringField(payload, "email"),
	}
	if claims.Sub == "" {
		return jwtIdentityClaims{}
	}

	topAcct := trimmedStringField(payload, "chatgpt_account_id")
	nestedAcct := ""
	if authClaim, ok := payload["https://api.openai.com/auth"].(map[string]any); ok {
		nestedAcct = trimmedStringField(authClaim, "chatgpt_account_id")
	}
	if topAcct != "" && nestedAcct != "" && topAcct != nestedAcct {
		return jwtIdentityClaims{}
	}
	if nestedAcct != "" {
		claims.ChatGPTAccountID = nestedAcct
	} else {
		claims.ChatGPTAccountID = topAcct
	}
	return claims
}

func decodeBase64URL(segment string) ([]byte, error) {
	if decoded, err := base64.RawURLEncoding.DecodeString(segment); err == nil {
		return decoded, nil
	}
	return base64.URLEncoding.DecodeString(segment)
}

func validateProviderRefresh(
	provider, srcType string,
	src, dst map[string]any,
	srcJWT, dstJWT jwtIdentityClaims,
	srcRT, dstRT string,
	acknowledgedUpload bool,
) bool {
	// Destination must hold non-empty access_token and refresh_token strings.
	if trimmedStringField(dst, "access_token") == "" || dstRT == "" {
		return false
	}

	// Verify timestamp validity, monotonicity, and genuine refresh advancement.
	expOK, expAdv := checkRFC3339Field(src, dst, "expired")
	if !expOK {
		return false
	}
	advanced := expAdv

	lrOK, lrAdv := checkRFC3339Field(src, dst, "last_refresh")
	if !lrOK {
		return false
	}

	if provider == "antigravity" {
		tsOK, tsAdv := checkUnixMillisField(src, dst, "timestamp")
		if !tsOK {
			return false
		}
		advanced = advanced || tsAdv
	} else {
		advanced = advanced || lrAdv
	}
	if !advanced {
		return false
	}

	allowedKeys := map[string]bool{
		"type":          true,
		"access_token":  true,
		"refresh_token": true,
		"expired":       true,
	}
	hasMatchedAnchor := false

	switch provider {
	case "codex":
		allowedKeys["last_refresh"] = true
		allowedKeys["id_token"] = true
		allowedKeys["plan_type"] = true
		allowedKeys["account_id"] = true
		allowedKeys["email"] = true

		if !validateMutableNonEmptyString(src, dst, "plan_type") {
			return false
		}
		if !validateCodexIDToken(src, dst, srcJWT, dstJWT) {
			return false
		}
		acctOK, acctMatched := validateCodexBackfillField(src, dst, "account_id", false, srcJWT.ChatGPTAccountID, dstJWT.ChatGPTAccountID)
		if !acctOK {
			return false
		}
		emailOK, emailMatched := validateCodexBackfillField(src, dst, "email", true, srcJWT.Email, dstJWT.Email)
		if !emailOK {
			return false
		}
		hasMatchedAnchor = acctMatched || emailMatched
		if srcJWT.Valid && dstJWT.Valid {
			if srcJWT.Sub != "" && srcJWT.Sub == dstJWT.Sub {
				hasMatchedAnchor = true
			}
			if srcJWT.ChatGPTAccountID != "" && srcJWT.ChatGPTAccountID == dstJWT.ChatGPTAccountID {
				hasMatchedAnchor = true
			}
			if srcJWT.Email != "" && strings.EqualFold(srcJWT.Email, dstJWT.Email) {
				hasMatchedAnchor = true
			}
		}

	case "claude":
		allowedKeys["last_refresh"] = true
		allowedKeys["email"] = true
		allowedKeys["account_uuid"] = true
		allowedKeys["organization_uuid"] = true
		allowedKeys["organization_name"] = true
		allowedKeys["claude_account_profile_checked_at"] = true
		allowedKeys["claude_device_ids"] = true
		allowedKeys["organization_type"] = true
		allowedKeys["rate_limit_tier"] = true

		emailOK, emailMatched := validateBackfillStringField(src, dst, "email", true)
		if !emailOK {
			return false
		}
		acctOK, acctMatched := validateBackfillStringField(src, dst, "account_uuid", false)
		if !acctOK {
			return false
		}
		orgUUIDOK, _ := validateBackfillStringField(src, dst, "organization_uuid", false)
		if !orgUUIDOK {
			return false
		}
		orgNameOK, _ := validateBackfillStringField(src, dst, "organization_name", false)
		if !orgNameOK {
			return false
		}
		if !validateBackfillRFC3339Field(src, dst, "claude_account_profile_checked_at") {
			return false
		}
		if !validateBackfillStringSliceField(src, dst, "claude_device_ids") {
			return false
		}
		if !validateOptionalMutableNonEmptyString(src, dst, "organization_type") {
			return false
		}
		if !validateOptionalMutableNonEmptyString(src, dst, "rate_limit_tier") {
			return false
		}
		hasMatchedAnchor = emailMatched || acctMatched

	case "antigravity":
		allowedKeys["timestamp"] = true
		allowedKeys["last_refresh"] = true
		allowedKeys["expires_in"] = true
		allowedKeys["email"] = true
		allowedKeys["project_id"] = true
		allowedKeys["paid_tier"] = true
		allowedKeys["cpa_signature_cache_grant"] = true
		allowedKeys["cpa_signature_cache_grant_binding"] = true
		allowedKeys["cpa_signature_cache_grant_home_binding"] = true
		allowedKeys[antigravityCapabilityHintsKey] = true

		if !validatePositiveFiniteNumberField(src, dst, "expires_in") {
			return false
		}
		emailOK, emailMatched := validateStableStringField(src, dst, "email", true)
		if !emailOK {
			return false
		}
		projOK, projMatched := validateBackfillStringField(src, dst, "project_id", false)
		if !projOK {
			return false
		}
		if !validateOptionalMutableNonEmptyString(src, dst, "paid_tier") {
			return false
		}
		if !validateAntigravitySignatureGrant(src, dst, srcRT, dstRT) {
			return false
		}
		if !validateAntigravityCapabilityHints(src, dst) {
			return false
		}
		hasMatchedAnchor = emailMatched || projMatched

	case "kimi":
		allowedKeys["last_refresh"] = true
		allowedKeys["device_id"] = true
		allowedKeys["domain"] = true
		allowedKeys["base_url"] = true

		// Only device_id is a unique per-account/device anchor for Kimi;
		// domain and base_url are shared across all users and must stay
		// unchanged when specified in source.
		devOK, devMatched := validateStableStringField(src, dst, "device_id", false)
		if !devOK {
			return false
		}
		hasMatchedAnchor = devMatched

		expectedDomain := "kimi.com"
		if srcType == "kimi-ai" || srcType == "kimi.ai" {
			expectedDomain = "kimi.ai"
		}
		effectiveDomain := expectedDomain
		if srcDom := trimmedStringField(src, "domain"); srcDom != "" {
			effectiveDomain = srcDom
		}
		if !validateKimiDefaultField(src, dst, "domain", expectedDomain, true) {
			return false
		}
		expectedBaseURL := "https://api.kimi.com/coding"
		if strings.EqualFold(effectiveDomain, "kimi.ai") {
			expectedBaseURL = "https://api.kimi.ai/coding"
		}
		if !validateKimiDefaultField(src, dst, "base_url", expectedBaseURL, false) {
			return false
		}

	case "xai":
		allowedKeys["last_refresh"] = true
		allowedKeys["id_token"] = true
		allowedKeys["token_type"] = true
		allowedKeys["expires_in"] = true
		allowedKeys["email"] = true
		allowedKeys["sub"] = true
		allowedKeys["base_url"] = true
		allowedKeys["auth_kind"] = true
		allowedKeys["token_endpoint"] = true

		if !validateMutableNonEmptyString(src, dst, "token_type") {
			return false
		}
		if !validatePositiveFiniteNumberField(src, dst, "expires_in") {
			return false
		}
		if !validateXAIIDToken(src, dst, srcJWT, dstJWT) {
			return false
		}
		subOK, subMatched := validateBackfillStringField(src, dst, "sub", false)
		if !subOK {
			return false
		}
		emailOK, emailMatched := validateBackfillStringField(src, dst, "email", true)
		if !emailOK {
			return false
		}
		// Ensure destination top-level sub/email agree with dstJWT claims when present.
		if dstSub := trimmedStringField(dst, "sub"); dstSub != "" && dstJWT.Valid && dstJWT.Sub != "" && dstSub != dstJWT.Sub {
			return false
		}
		if dstEmail := trimmedStringField(dst, "email"); dstEmail != "" && dstJWT.Valid && dstJWT.Email != "" && !strings.EqualFold(dstEmail, dstJWT.Email) {
			return false
		}
		baseURLOK, _ := validateBackfillStringField(src, dst, "base_url", false)
		if !baseURLOK {
			return false
		}
		if !validateXAIAuthKindField(src, dst) {
			return false
		}
		if !validateXAITokenEndpoint(src, dst) {
			return false
		}
		hasMatchedAnchor = subMatched || emailMatched
		if srcJWT.Valid && dstJWT.Valid {
			if srcJWT.Sub != "" && srcJWT.Sub == dstJWT.Sub {
				hasMatchedAnchor = true
			}
			if srcJWT.Email != "" && strings.EqualFold(srcJWT.Email, dstJWT.Email) {
				hasMatchedAnchor = true
			}
		}

	default:
		return false
	}

	// Identity fields are consistency checks only. Rotation without an account
	// anchor (e.g. Kimi's optional device_id) is valid only with upload provenance.
	if !hasMatchedAnchor && dstRT != srcRT && !acknowledgedUpload {
		return false
	}

	// Strict equality for every non-mutable key (user config, unknown/custom fields, etc.).
	for k, srcVal := range src {
		if allowedKeys[k] {
			continue
		}
		dstVal, hasDst := dst[k]
		if !hasDst || !equalConfigValue(srcVal, dstVal) {
			return false
		}
	}
	for k := range dst {
		if allowedKeys[k] {
			continue
		}
		if _, hasSrc := src[k]; !hasSrc {
			return false
		}
	}

	return true
}

func validateCodexIDToken(src, dst map[string]any, srcJWT, dstJWT jwtIdentityClaims) bool {
	srcRaw, hasSrc := src["id_token"]
	dstRaw, hasDst := dst["id_token"]

	srcStr := ""
	if hasSrc {
		s, ok := srcRaw.(string)
		if !ok {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		srcStr = strings.TrimSpace(s)
	}
	if !hasDst {
		return srcStr == ""
	}
	dstStrRaw, ok := dstRaw.(string)
	if !ok {
		return false
	}
	dstStr := strings.TrimSpace(dstStrRaw)
	if dstStr == "" {
		return srcStr == ""
	}
	if !dstJWT.Valid {
		return false
	}
	if srcJWT.Valid {
		if srcJWT.Sub != "" && dstJWT.Sub != srcJWT.Sub {
			return false
		}
		if srcJWT.ChatGPTAccountID != "" && dstJWT.ChatGPTAccountID != srcJWT.ChatGPTAccountID {
			return false
		}
		if srcJWT.Email != "" && (dstJWT.Email == "" || !strings.EqualFold(srcJWT.Email, dstJWT.Email)) {
			return false
		}
	}
	if dstAcct := trimmedStringField(dst, "account_id"); dstAcct != "" && dstJWT.ChatGPTAccountID != "" && dstAcct != dstJWT.ChatGPTAccountID {
		return false
	}
	if dstEmail := trimmedStringField(dst, "email"); dstEmail != "" && dstJWT.Email != "" && !strings.EqualFold(dstEmail, dstJWT.Email) {
		return false
	}
	return true
}

func validateXAIIDToken(src, dst map[string]any, srcJWT, dstJWT jwtIdentityClaims) bool {
	srcRaw, hasSrc := src["id_token"]
	dstRaw, hasDst := dst["id_token"]

	srcStr := ""
	if hasSrc {
		s, ok := srcRaw.(string)
		if !ok {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		srcStr = strings.TrimSpace(s)
	}
	if !hasDst {
		return srcStr == ""
	}
	dstStrRaw, ok := dstRaw.(string)
	if !ok {
		return false
	}
	dstStr := strings.TrimSpace(dstStrRaw)
	if dstStr == "" {
		return srcStr == ""
	}
	if !dstJWT.Valid {
		return false
	}
	if srcJWT.Valid {
		if dstJWT.Sub != srcJWT.Sub {
			return false
		}
		if srcJWT.Email != "" && (dstJWT.Email == "" || !strings.EqualFold(srcJWT.Email, dstJWT.Email)) {
			return false
		}
	}
	return true
}

func validateCodexBackfillField(src, dst map[string]any, key string, caseInsensitive bool, srcClaim, dstClaim string) (ok bool, matchedAnchor bool) {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw), false
		}
		srcTrimmed := strings.TrimSpace(srcStr)
		if srcTrimmed != "" {
			dstStr, dstIsStr := dstRaw.(string)
			if !hasDst || !dstIsStr {
				return false, false
			}
			dstTrimmed := strings.TrimSpace(dstStr)
			if dstTrimmed == "" {
				return false, false
			}
			if caseInsensitive {
				if !strings.EqualFold(srcTrimmed, dstTrimmed) {
					return false, false
				}
			} else if srcTrimmed != dstTrimmed {
				return false, false
			}
			return true, true
		}
		// Source has explicit empty string.
		if !hasDst {
			return false, false
		}
		dstStr, dstIsStr := dstRaw.(string)
		if !dstIsStr {
			return false, false
		}
		dstTrimmed := strings.TrimSpace(dstStr)
		if dstTrimmed == "" {
			return true, false
		}
		return matchesJWTClaim(dstTrimmed, dstClaim, srcClaim, caseInsensitive), false
	}

	// Absent in source.
	if !hasDst {
		return true, false
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false, false
	}
	dstTrimmed := strings.TrimSpace(dstStr)
	if dstTrimmed == "" {
		return false, false
	}
	return matchesJWTClaim(dstTrimmed, dstClaim, srcClaim, caseInsensitive), false
}

func matchesJWTClaim(value, dstClaim, srcClaim string, caseInsensitive bool) bool {
	claim := dstClaim
	if claim == "" {
		claim = srcClaim
	}
	if claim == "" {
		return false
	}
	if caseInsensitive {
		return strings.EqualFold(value, claim)
	}
	return value == claim
}

func validateBackfillStringField(src, dst map[string]any, key string, caseInsensitive bool) (ok bool, matchedAnchor bool) {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw), false
		}
		srcTrimmed := strings.TrimSpace(srcStr)
		if srcTrimmed != "" {
			dstStr, dstIsStr := dstRaw.(string)
			if !hasDst || !dstIsStr {
				return false, false
			}
			dstTrimmed := strings.TrimSpace(dstStr)
			if dstTrimmed == "" {
				return false, false
			}
			if caseInsensitive {
				if !strings.EqualFold(srcTrimmed, dstTrimmed) {
					return false, false
				}
			} else if srcTrimmed != dstTrimmed {
				return false, false
			}
			return true, true
		}
		// Source had empty string: destination may keep empty string or backfill non-empty.
		if !hasDst {
			return false, false
		}
		_, dstIsStr := dstRaw.(string)
		return dstIsStr, false
	}

	if !hasDst {
		return true, false
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false, false
	}
	return strings.TrimSpace(dstStr) != "", false
}

func validateStableStringField(src, dst map[string]any, key string, caseInsensitive bool) (ok bool, matchedAnchor bool) {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if !hasSrc {
		return !hasDst, false
	}
	if !hasDst {
		return false, false
	}
	srcStr, srcIsStr := srcRaw.(string)
	dstStr, dstIsStr := dstRaw.(string)
	if !srcIsStr || !dstIsStr {
		return equalConfigValue(srcRaw, dstRaw), false
	}
	srcTrimmed := strings.TrimSpace(srcStr)
	dstTrimmed := strings.TrimSpace(dstStr)
	if srcTrimmed == "" {
		return srcStr == dstStr, false
	}
	if caseInsensitive {
		if !strings.EqualFold(srcTrimmed, dstTrimmed) {
			return false, false
		}
	} else if srcTrimmed != dstTrimmed {
		return false, false
	}
	return true, true
}

func validateKimiDefaultField(src, dst map[string]any, key, expectedDefault string, caseInsensitive bool) bool {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		srcTrimmed := strings.TrimSpace(srcStr)
		if srcTrimmed != "" {
			dstStr, dstIsStr := dstRaw.(string)
			if !hasDst || !dstIsStr {
				return false
			}
			dstTrimmed := strings.TrimSpace(dstStr)
			if caseInsensitive {
				return strings.EqualFold(srcTrimmed, dstTrimmed)
			}
			return srcTrimmed == dstTrimmed
		}
		if !hasDst {
			return false
		}
		dstStr, dstIsStr := dstRaw.(string)
		if !dstIsStr {
			return false
		}
		dstTrimmed := strings.TrimSpace(dstStr)
		if dstTrimmed == "" {
			return true
		}
		if caseInsensitive {
			return strings.EqualFold(dstTrimmed, expectedDefault)
		}
		return dstTrimmed == expectedDefault
	}

	if !hasDst {
		return true
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false
	}
	dstTrimmed := strings.TrimSpace(dstStr)
	if caseInsensitive {
		return strings.EqualFold(dstTrimmed, expectedDefault)
	}
	return dstTrimmed == expectedDefault
}

func validateXAIAuthKindField(src, dst map[string]any) bool {
	srcRaw, hasSrc := src["auth_kind"]
	dstRaw, hasDst := dst["auth_kind"]

	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		srcTrimmed := strings.TrimSpace(srcStr)
		if srcTrimmed != "" {
			dstStr, dstIsStr := dstRaw.(string)
			if !hasDst || !dstIsStr {
				return false
			}
			return strings.EqualFold(srcTrimmed, strings.TrimSpace(dstStr))
		}
		if !hasDst {
			return false
		}
		dstStr, dstIsStr := dstRaw.(string)
		if !dstIsStr {
			return false
		}
		dstTrimmed := strings.TrimSpace(dstStr)
		return dstTrimmed == "" || strings.EqualFold(dstTrimmed, "oauth")
	}

	if !hasDst {
		return true
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(dstStr), "oauth")
}

func validateMutableNonEmptyString(src, dst map[string]any, key string) bool {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	srcNonEmpty := false
	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		srcNonEmpty = strings.TrimSpace(srcStr) != ""
	}
	if !hasDst {
		return !srcNonEmpty
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false
	}
	if strings.TrimSpace(dstStr) == "" {
		return hasSrc && !srcNonEmpty
	}
	return true
}

// validateOptionalMutableNonEmptyString preserves an untouched source value
// (including legacy empty strings), deletes when cleared upstream, and
// requires newly added or modified values in dst to be non-empty strings.
func validateOptionalMutableNonEmptyString(src, dst map[string]any, key string) bool {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]
	if hasSrc && hasDst && equalConfigValue(srcRaw, dstRaw) {
		return true
	}
	if !hasDst {
		return true
	}
	dstStr, dstIsStr := dstRaw.(string)
	return dstIsStr && strings.TrimSpace(dstStr) != ""
}

// antigravitySignatureBinding mirrors CPA's AntigravitySignatureGrant token
// binding format ("grant:" + first 8 bytes of sha256(rt + "\x00" + at) hex).
func antigravitySignatureBinding(refreshToken, accessToken string) string {
	rt := strings.TrimSpace(refreshToken)
	at := strings.TrimSpace(accessToken)
	if rt == "" && at == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(rt + "\x00" + at))
	return "grant:" + hex.EncodeToString(digest[:8])
}

// validateAntigravitySignatureGrant enforces CPA's AntigravitySignatureGrant and
// BindAntigravitySignatureGrant invariants when signature grant keys evolve.
func validateAntigravitySignatureGrant(src, dst map[string]any, srcRT, dstRT string) bool {
	const (
		grantKey       = "cpa_signature_cache_grant"
		bindingKey     = "cpa_signature_cache_grant_binding"
		homeBindingKey = "cpa_signature_cache_grant_home_binding"
	)

	srcGrantRaw, hasSrcGrant := src[grantKey]
	srcBindRaw, hasSrcBind := src[bindingKey]
	srcHomeRaw, hasSrcHome := src[homeBindingKey]
	dstGrantRaw, hasDstGrant := dst[grantKey]
	dstBindRaw, hasDstBind := dst[bindingKey]
	dstHomeRaw, hasDstHome := dst[homeBindingKey]

	// Standalone Managed CPA never introduces home_binding when absent in src.
	if !hasSrcHome && hasDstHome {
		return false
	}

	if hasDstGrant {
		s, ok := dstGrantRaw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return false
		}
	}
	if hasDstBind {
		s, ok := dstBindRaw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return false
		}
	}

	grantUnchanged := hasSrcGrant == hasDstGrant && (!hasSrcGrant || equalConfigValue(srcGrantRaw, dstGrantRaw))
	bindUnchanged := hasSrcBind == hasDstBind && (!hasSrcBind || equalConfigValue(srcBindRaw, dstBindRaw))
	if grantUnchanged && bindUnchanged {
		if !hasSrcHome {
			return !hasDstHome
		}
		if hasDstHome {
			return equalConfigValue(srcHomeRaw, dstHomeRaw)
		}
		// hasSrcHome && !hasDstHome: fall through to verify that dst carries a
		// valid standalone re-bind (e.g. a refresh returning unchanged tokens
		// that clears home_binding via BindAntigravitySignatureGrant(id, "")).
	}

	srcAT := trimmedStringField(src, "access_token")
	dstAT := trimmedStringField(dst, "access_token")
	srcBinding := antigravitySignatureBinding(srcRT, srcAT)
	dstBinding := antigravitySignatureBinding(dstRT, dstAT)
	if srcBinding == "" || dstBinding == "" {
		return false
	}

	expectedGrant := srcBinding
	if srcGrant := trimmedStringField(src, grantKey); srcGrant != "" && trimmedStringField(src, bindingKey) == srcBinding {
		expectedGrant = srcGrant
	}

	dstGrant, hasGrantStr := dstGrantRaw.(string)
	dstBind, hasBindStr := dstBindRaw.(string)
	return hasDstGrant && hasDstBind && hasGrantStr && hasBindStr &&
		dstGrant == expectedGrant && dstBind == dstBinding && !hasDstHome
}

const antigravityCapabilityHintsKey = "antigravity_capability_hints"

func equalCredentialMapExcept(src, dst map[string]any, skipKey string) bool {
	for k, srcVal := range src {
		if k == skipKey {
			continue
		}
		dstVal, hasDst := dst[k]
		if !hasDst || !equalConfigValue(srcVal, dstVal) {
			return false
		}
	}
	for k := range dst {
		if k == skipKey {
			continue
		}
		if _, hasSrc := src[k]; !hasSrc {
			return false
		}
	}
	return true
}

// validateAntigravityCapabilityHints enforces CPA v8's persisted
// antigravity_capability_hints contract (BuildPersistedAntigravityCapabilityHints
// and persistAntigravityCapabilityHints). Untouched source hints are preserved;
// strict AICode denial persists JSON null rather than deleting the key; any new
// or updated object must contain only the documented CPA keys and value shapes.
func validateAntigravityCapabilityHints(src, dst map[string]any) bool {
	srcRaw, hasSrc := src[antigravityCapabilityHintsKey]
	dstRaw, hasDst := dst[antigravityCapabilityHintsKey]

	if hasSrc && hasDst && equalConfigValue(srcRaw, dstRaw) {
		return true
	}
	if !hasDst {
		// CPA's persistAntigravityCapabilityHints clears hints by persisting
		// JSON null via PersistMetadataEntry rather than deleting the key.
		return !hasSrc
	}
	if dstRaw == nil {
		// Strict AICode denial persists "antigravity_capability_hints": null.
		return true
	}
	hints, ok := dstRaw.(map[string]any)
	if !ok {
		return false
	}

	// model_ids is always written by BuildPersistedAntigravityCapabilityHints
	// (an empty array [] is valid for a known-empty catalog).
	rawModelIDs, hasModelIDs := hints["model_ids"]
	if !hasModelIDs || !isAntigravityStringList(rawModelIDs, true) {
		return false
	}

	for key, val := range hints {
		switch key {
		case "model_ids":
			// Validated above.
		case "unavailable_model_ids",
			"web_search_model_ids",
			"adaptiveThinkingModelIds",
			"thoughtCirculationModelIds",
			"deferredToolLoadingModelIds",
			"midConversationDeveloperInstructionsModelIds":
			if !isAntigravityStringList(val, true) {
				return false
			}
		case "project_id":
			proj, ok := isTrimmedNonEmptyString(val)
			if !ok {
				return false
			}
			if dstProj := antigravityCredentialProjectID(dst); dstProj != "" && proj != dstProj {
				return false
			}
			if srcProj := antigravityCredentialProjectID(src); srcProj != "" && proj != srcProj {
				return false
			}
		case "endpoint":
			if !isValidAntigravityPersistedEndpoint(val) {
				return false
			}
		case "route_fingerprint",
			"grant_fingerprint",
			"aicode_user_tier",
			"aicode_user_tier_endpoint",
			"aicode_catalog_endpoint":
			if _, ok := isTrimmedNonEmptyString(val); !ok {
				return false
			}
		case "updated_at", "expires_at":
			s, ok := val.(string)
			if !ok {
				return false
			}
			if _, ok := parseStrictRFC3339(s); !ok {
				return false
			}
		case "thinking_web_search", "aicode_experiment_flags":
			if !isAntigravityBoolMap(val) {
				return false
			}
		case "deprecated_model_reroutes":
			if !isAntigravityStringMap(val, true) {
				return false
			}
		case "deprecated_model_enums", "aicode_experiences":
			if !isAntigravityStringMap(val, false) {
				return false
			}
		case "modelThinkingLevels":
			if !isAntigravityThinkingLevelMap(val) {
				return false
			}
		case "aicode_flags_loaded":
			if _, ok := val.(bool); !ok {
				return false
			}
		case "tieredModelIds":
			if !isValidAntigravityTieredModelIDs(val) {
				return false
			}
		case "aicode_surface_config":
			if !isValidAntigravityAICodeSurfaceConfig(val) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func antigravityCredentialProjectID(obj map[string]any) string {
	for _, key := range []string{"project_id", "projectId", "project"} {
		if v := trimmedStringField(obj, key); v != "" {
			return v
		}
	}
	return ""
}

func isTrimmedNonEmptyString(raw any) (string, bool) {
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed != s {
		return "", false
	}
	return s, true
}

func isAntigravityStringList(raw any, allowEmpty bool) bool {
	items, ok := raw.([]any)
	if !ok {
		return false
	}
	if !allowEmpty && len(items) == 0 {
		return false
	}
	for _, item := range items {
		if _, ok := isTrimmedNonEmptyString(item); !ok {
			return false
		}
	}
	return true
}

func isValidAntigravityPersistedEndpoint(raw any) bool {
	s, ok := isTrimmedNonEmptyString(raw)
	if !ok || strings.HasSuffix(s, "/") || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(s)
	if err != nil ||
		parsed.Scheme != "https" ||
		parsed.Hostname() == "" ||
		parsed.User != nil ||
		parsed.Opaque != "" ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" ||
		strings.Contains(s, "#") {
		return false
	}
	if portStr := parsed.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return false
		}
	} else if strings.HasSuffix(parsed.Host, ":") {
		return false
	}
	return true
}

func isAntigravityBoolMap(raw any) bool {
	entries, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	for k, v := range entries {
		if _, ok := isTrimmedNonEmptyString(k); !ok {
			return false
		}
		if _, ok := v.(bool); !ok {
			return false
		}
	}
	return true
}

func isAntigravityStringMap(raw any, rejectSelfReroute bool) bool {
	entries, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	for k, v := range entries {
		key, ok := isTrimmedNonEmptyString(k)
		if !ok {
			return false
		}
		val, ok := isTrimmedNonEmptyString(v)
		if !ok {
			return false
		}
		if rejectSelfReroute && strings.EqualFold(key, val) {
			return false
		}
	}
	return true
}

func isAntigravityThinkingLevelMap(raw any) bool {
	entries, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	for k, v := range entries {
		if _, ok := isTrimmedNonEmptyString(k); !ok {
			return false
		}
		level, ok := isTrimmedNonEmptyString(v)
		if !ok || !isCanonicalAntigravityThinkingLevel(level) {
			return false
		}
	}
	return true
}

func isCanonicalAntigravityThinkingLevel(level string) bool {
	switch level {
	case "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func isValidAntigravityTieredModelIDs(raw any) bool {
	tiered, ok := raw.(map[string]any)
	if !ok || len(tiered) == 0 {
		return false
	}
	for k, v := range tiered {
		switch k {
		case "flashLite", "flash", "pro":
			if !isAntigravityStringList(v, false) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func isValidAntigravityAICodeSurfaceConfig(raw any) bool {
	sc, ok := raw.(map[string]any)
	if !ok || len(sc) == 0 {
		return false
	}
	for k, v := range sc {
		switch k {
		case "imageGenerationExperiences",
			"commitMessageExperiences",
			"webSearchExperiences",
			"agentExperiences",
			"tieredFlashLiteExperiences",
			"tieredFlashExperiences",
			"tieredProExperiences",
			"audioTranscriptionExperiences":
			if !isValidAntigravityAICodeExperienceGroup(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func isValidAntigravityAICodeExperienceGroup(raw any) bool {
	group, ok := raw.(map[string]any)
	if !ok || len(group) == 0 {
		return false
	}
	for k, v := range group {
		switch k {
		case "experienceNames":
			if !isAntigravityStringList(v, false) {
				return false
			}
		case "defaultExperience":
			if _, ok := isTrimmedNonEmptyString(v); !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// validateXAITokenEndpoint mirrors RefreshXAI and xai.ValidateOAuthEndpoint:
// it preserves/whitespace-normalizes an existing non-empty HTTPS x.ai
// token_endpoint without userinfo, query, fragment, or opaque syntax, and
// forbids introducing or redirecting to another endpoint.
func validateXAITokenEndpoint(src, dst map[string]any) bool {
	srcRaw, hasSrc := src["token_endpoint"]
	dstRaw, hasDst := dst["token_endpoint"]
	if !hasSrc {
		return !hasDst
	}
	srcStr, isStr := srcRaw.(string)
	if !isStr {
		return hasDst && equalConfigValue(srcRaw, dstRaw)
	}
	srcTrimmed := strings.TrimSpace(srcStr)
	if srcTrimmed == "" {
		if !hasDst {
			return false
		}
		dstStr, dstIsStr := dstRaw.(string)
		return dstIsStr && dstStr == srcStr
	}
	if !hasDst {
		return false
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr || dstStr != srcTrimmed {
		return false
	}
	parsed, err := url.Parse(dstStr)
	if err != nil ||
		parsed.Scheme != "https" ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" ||
		strings.Contains(dstStr, "#") ||
		parsed.Opaque != "" {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return host == "x.ai" || (strings.HasSuffix(host, ".x.ai") && !strings.HasPrefix(host, "."))
}

func validateBackfillRFC3339Field(src, dst map[string]any, key string) bool {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		if strings.TrimSpace(srcStr) != "" {
			return hasDst && equalConfigValue(srcRaw, dstRaw)
		}
		if !hasDst {
			return false
		}
		dstStr, dstIsStr := dstRaw.(string)
		if !dstIsStr {
			return false
		}
		if dstStr == "" {
			return true
		}
		_, ok := parseStrictRFC3339(dstStr)
		return ok
	}

	if !hasDst {
		return true
	}
	dstStr, dstIsStr := dstRaw.(string)
	if !dstIsStr {
		return false
	}
	_, ok := parseStrictRFC3339(dstStr)
	return ok
}

func validateBackfillStringSliceField(src, dst map[string]any, key string) bool {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	srcEmpty := !hasSrc
	if hasSrc {
		if slice, ok := srcRaw.([]any); ok && len(slice) == 0 {
			srcEmpty = true
		}
	}
	if !srcEmpty {
		return hasDst && equalConfigValue(srcRaw, dstRaw)
	}
	if !hasDst {
		return !hasSrc
	}
	dstSlice, ok := dstRaw.([]any)
	if !ok {
		return false
	}
	if len(dstSlice) == 0 {
		return hasSrc
	}
	for _, entry := range dstSlice {
		s, isStr := entry.(string)
		if !isStr || strings.TrimSpace(s) == "" {
			return false
		}
	}
	return true
}

func validatePositiveFiniteNumberField(src, dst map[string]any, key string) bool {
	_, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if !hasDst {
		return !hasSrc
	}
	_, ok := parsePositiveFiniteNumber(dstRaw)
	return ok
}

func checkRFC3339Field(src, dst map[string]any, key string) (ok bool, advanced bool) {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	var srcTime time.Time
	srcHasTime := false
	if hasSrc {
		srcStr, isStr := srcRaw.(string)
		if !isStr {
			return false, false
		}
		if strings.TrimSpace(srcStr) != "" {
			parsed, parsedOK := parseStrictRFC3339(srcStr)
			if !parsedOK {
				return false, false
			}
			srcTime = parsed
			srcHasTime = true
		}
	}

	var dstTime time.Time
	dstHasTime := false
	if hasDst {
		dstStr, isStr := dstRaw.(string)
		if !isStr {
			return false, false
		}
		parsed, parsedOK := parseStrictRFC3339(dstStr)
		if !parsedOK {
			return false, false
		}
		dstTime = parsed
		dstHasTime = true
	}

	if srcHasTime && !dstHasTime {
		return false, false
	}
	if srcHasTime && dstHasTime {
		if dstTime.Before(srcTime) {
			return false, false
		}
		return true, dstTime.After(srcTime)
	}
	if dstHasTime {
		return true, true
	}
	return true, false
}

func checkUnixMillisField(src, dst map[string]any, key string) (ok bool, advanced bool) {
	srcRaw, hasSrc := src[key]
	dstRaw, hasDst := dst[key]

	if hasSrc {
		srcTS, srcOK := parsePositiveFiniteInt64(srcRaw)
		if !srcOK {
			return false, false
		}
		if !hasDst {
			return false, false
		}
		dstTS, dstOK := parsePositiveFiniteInt64(dstRaw)
		if !dstOK || dstTS < srcTS {
			return false, false
		}
		return true, dstTS > srcTS
	}
	if hasDst {
		_, dstOK := parsePositiveFiniteInt64(dstRaw)
		return dstOK, dstOK
	}
	return true, false
}

func parseStrictRFC3339(raw string) (time.Time, bool) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func parsePositiveFiniteInt64(raw any) (int64, bool) {
	switch typed := raw.(type) {
	case json.Number:
		n, err := typed.Int64()
		return n, err == nil && n > 0
	case int64:
		return typed, typed > 0
	case int:
		return int64(typed), typed > 0
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed <= 0 || math.Trunc(typed) != typed || typed > math.MaxInt64 {
			return 0, false
		}
		return int64(typed), true
	default:
		return 0, false
	}
}

func parsePositiveFiniteNumber(raw any) (float64, bool) {
	switch typed := raw.(type) {
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed > 0
	case int64:
		return float64(typed), typed > 0
	case int:
		return float64(typed), typed > 0
	default:
		return 0, false
	}
}
