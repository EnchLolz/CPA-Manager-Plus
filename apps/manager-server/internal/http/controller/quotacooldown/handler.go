package quotacooldown

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type Handler struct {
	App *app.Context
}

// cooldownItem is the minimal, read-only view of an active quota cooldown that
// the panel needs to render a derived hint on the auth file card. The account
// snapshot is included only as the credential discriminator required to avoid
// assigning one shared-file cooldown to a sibling account.
type cooldownItem struct {
	CooldownID           int64                        `json:"cooldownId"`
	UpdatedAtMs          int64                        `json:"updatedAtMs"`
	AuthFileName         string                       `json:"authFileName"`
	AuthIndex            string                       `json:"authIndex"`
	AccountID            string                       `json:"accountId,omitempty"`
	AccountSnapshot      string                       `json:"accountSnapshot,omitempty"`
	IdentityConflict     bool                         `json:"identityConflict,omitempty"`
	EarlyRecoveryBlocked bool                         `json:"earlyRecoveryBlocked,omitempty"`
	Provider             string                       `json:"provider"`
	Owner                string                       `json:"owner"`
	ReasonCode           string                       `json:"reasonCode,omitempty"`
	WindowKind           string                       `json:"windowKind,omitempty"`
	Evidence             *usage.ProviderUsageMetadata `json:"evidence,omitempty"`
	RecoverAtMs          int64                        `json:"recoverAtMs"`
	DisabledAtMs         int64                        `json:"disabledAtMs"`
	CreatedAtMs          int64                        `json:"createdAtMs"`
}

type listResponse struct {
	Items []cooldownItem `json:"items"`
}

// Handle exposes the read-only active cooldown list and generation-bound,
// event-driven recovery for CPAMP-owned Codex and Claude cooldowns.
func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	path := strings.TrimRight(r.URL.Path, "/")
	if path != "/usage-service/quota-cooldowns" &&
		path != "/usage-service/quota-cooldowns/recover" {
		response.MethodNotAllowed(w)
		return
	}
	if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
		return
	}

	switch path {
	case "/usage-service/quota-cooldowns":
		if r.Method != http.MethodGet {
			response.MethodNotAllowed(w)
			return
		}
		h.handleList(w, r)
	case "/usage-service/quota-cooldowns/recover":
		if r.Method != http.MethodPost {
			response.MethodNotAllowed(w)
			return
		}
		h.handleRecover(w, r)
	}
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	cooldowns, err := h.App.Store.QuotaCooldowns.ListActive(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]cooldownItem, 0, len(cooldowns))
	for _, c := range cooldowns {
		items = append(items, mapCooldown(c))
	}
	w.Header().Set("Cache-Control", "no-store")
	response.JSON(w, http.StatusOK, listResponse{Items: items})
}

type recoverRequest struct {
	CooldownID              json.RawMessage `json:"cooldownId"`
	UpdatedAtMs             json.RawMessage `json:"updatedAtMs"`
	AuthFileName            string          `json:"authFileName"`
	AuthIndex               string          `json:"authIndex"`
	Provider                string          `json:"provider"`
	Mode                    json.RawMessage `json:"mode"`
	ExpectedCooldownID      json.RawMessage `json:"expectedCooldownId"`
	ExpectedUpdatedAtMs     json.RawMessage `json:"expectedUpdatedAtMs"`
	ExpectedAccountID       json.RawMessage `json:"expectedAccountId"`
	ExpectedAccountSnapshot json.RawMessage `json:"expectedAccountSnapshot"`
}

type recoverResponse struct {
	Recovered bool   `json:"recovered"`
	Reason    string `json:"reason,omitempty"`
}

func (h *Handler) handleRecover(w http.ResponseWriter, r *http.Request) {
	var req recoverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, err)
		return
	}
	req.AuthFileName = strings.TrimSpace(req.AuthFileName)
	req.AuthIndex = strings.TrimSpace(req.AuthIndex)
	req.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	if req.AuthFileName == "" || req.AuthIndex == "" || (req.Provider != "codex" && req.Provider != "claude") {
		response.JSON(w, http.StatusBadRequest, map[string]string{
			"error": "authFileName, authIndex, provider (codex or claude), cooldownId, and updatedAtMs are required",
		})
		return
	}
	expected, errMsg := parseRecoverExpectation(req)
	if errMsg != "" {
		response.JSON(w, http.StatusBadRequest, map[string]string{
			"error": errMsg,
		})
		return
	}
	if h.App.QuotaCooldownRecoveryService == nil {
		response.JSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "quota cooldown recovery service is unavailable",
		})
		return
	}
	recovered, err := h.App.QuotaCooldownRecoveryService.RecoverOwnedCooldown(
		r.Context(),
		req.AuthFileName,
		req.AuthIndex,
		req.Provider,
		expected,
	)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	result := recoverResponse{Recovered: recovered}
	if req.Provider == "claude" && !recovered {
		result.Reason = "cooldown_or_credential_no_longer_matches"
	}
	response.JSON(w, http.StatusOK, result)
}

func parseRecoverExpectation(req recoverRequest) (*model.QuotaCooldownRecoveryExpectation, string) {
	cooldownID, hasCooldownID, ok := parsePositiveInt64Field(req.CooldownID)
	if !ok {
		return nil, "cooldownId must be a positive integer"
	}
	updatedAtMs, hasUpdatedAtMs, ok := parsePositiveInt64Field(req.UpdatedAtMs)
	if !ok {
		return nil, "updatedAtMs must be a positive integer"
	}
	expectedID, hasExpectedID, ok := parsePositiveInt64Field(req.ExpectedCooldownID)
	if !ok {
		return nil, "expectedCooldownId must be a positive integer"
	}
	expectedUpdatedAtMs, hasExpectedUpdatedAtMs, ok := parsePositiveInt64Field(req.ExpectedUpdatedAtMs)
	if !ok {
		return nil, "expectedUpdatedAtMs must be a positive integer"
	}

	conditional := hasExpectedID || hasExpectedUpdatedAtMs
	if len(req.Mode) > 0 {
		mode, ok := parseNonNullStringField(req.Mode)
		if !ok || strings.TrimSpace(mode) != "conditional" {
			return nil, "mode must be conditional when provided"
		}
		conditional = true
	}
	if req.Provider == "claude" {
		if len(req.Mode) == 0 {
			return nil, "mode must be conditional for Claude"
		}
		if !hasCooldownID || !hasUpdatedAtMs {
			return nil, "cooldownId and updatedAtMs are required for Claude"
		}
	}

	if hasCooldownID && hasExpectedID && cooldownID != expectedID {
		return nil, "cooldownId and expectedCooldownId must match"
	}
	if hasUpdatedAtMs && hasExpectedUpdatedAtMs && updatedAtMs != expectedUpdatedAtMs {
		return nil, "updatedAtMs and expectedUpdatedAtMs must match"
	}
	resolvedID := cooldownID
	if resolvedID <= 0 {
		resolvedID = expectedID
	}
	resolvedUpdatedAtMs := updatedAtMs
	if resolvedUpdatedAtMs <= 0 {
		resolvedUpdatedAtMs = expectedUpdatedAtMs
	}
	if resolvedID <= 0 || resolvedUpdatedAtMs <= 0 {
		return nil, "authFileName, authIndex, provider=codex, cooldownId, and updatedAtMs are required"
	}

	expected := &model.QuotaCooldownRecoveryExpectation{
		ID:          resolvedID,
		UpdatedAtMS: resolvedUpdatedAtMs,
		Conditional: conditional,
	}
	if req.Provider == "claude" {
		if len(req.ExpectedAccountID) > 0 {
			return nil, "expectedAccountId is not supported for Claude"
		}
		if len(req.ExpectedAccountSnapshot) > 0 {
			raw, ok := parseNonNullStringField(req.ExpectedAccountSnapshot)
			snapshot, valid := usageidentity.NormalizeClaudeAccountSnapshot(raw)
			if !ok || !valid {
				return nil, "expectedAccountSnapshot must be a valid Claude account snapshot"
			}
			expected.AccountSnapshot = snapshot
		}
		return expected, ""
	}

	if len(req.ExpectedAccountID) > 0 {
		rawAccountID, ok := parseNonNullStringField(req.ExpectedAccountID)
		if !ok {
			return nil, "expectedAccountId must be a valid Codex workspace ID"
		}
		workspace, ok := usageidentity.NormalizeCodexWorkspaceSnapshot(rawAccountID)
		if !ok {
			return nil, "expectedAccountId must be a valid Codex workspace ID"
		}
		expected.AccountID = workspace
		expected.Conditional = true
	}
	if len(req.ExpectedAccountSnapshot) > 0 {
		rawSnapshot, ok := parseNonNullStringField(req.ExpectedAccountSnapshot)
		if !ok {
			return nil, "expectedAccountSnapshot must be a valid Codex account snapshot"
		}
		member, ok := usageidentity.NormalizeCodexMemberSnapshot(rawSnapshot)
		if !ok {
			return nil, "expectedAccountSnapshot must be a valid Codex account snapshot"
		}
		expected.AccountSnapshot = member
		expected.Conditional = true
	}
	return expected, ""
}

func parsePositiveInt64Field(raw json.RawMessage) (int64, bool, bool) {
	if len(raw) == 0 {
		return 0, false, true
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, true, false
	}
	var value int64
	if err := json.Unmarshal(trimmed, &value); err != nil || value <= 0 {
		return 0, true, false
	}
	return value, true, true
}

func parseNonNullStringField(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func mapCooldown(c model.QuotaCooldown) cooldownItem {
	accountID := ""
	accountSnapshot := c.AccountSnapshot
	identityConflict := false
	if c.Provider == "codex" {
		workspace, member, present, valid := usageidentity.ReadCodexCooldownIdentity(c.EvidenceJSON, c.AccountSnapshot)
		identityConflict = !valid
		if present && valid {
			accountID = workspace
			accountSnapshot = member
		}
	}
	return cooldownItem{
		CooldownID:           c.ID,
		UpdatedAtMs:          c.UpdatedAtMS,
		AuthFileName:         c.AuthFileName,
		AuthIndex:            c.AuthIndex,
		AccountID:            accountID,
		AccountSnapshot:      accountSnapshot,
		IdentityConflict:     identityConflict,
		EarlyRecoveryBlocked: (c.Provider == "codex" || c.Provider == "claude") && c.PreDisabledState,
		Provider:             c.Provider,
		Owner:                c.Owner,
		ReasonCode:           c.ReasonCode,
		WindowKind:           c.WindowKind,
		Evidence:             parseCooldownEvidence(c.EvidenceJSON, c.RecoverAtMS),
		RecoverAtMs:          c.RecoverAtMS,
		DisabledAtMs:         c.DisabledAtMS,
		CreatedAtMs:          c.CreatedAtMS,
	}
}

func parseCooldownEvidence(raw string, recoverAtMS int64) *usage.ProviderUsageMetadata {
	if !json.Valid([]byte(raw)) {
		return nil
	}
	var parsed usage.ProviderUsageMetadata
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	evidence := usage.NormalizeProviderUsageMetadata(&parsed)
	if evidence == nil || evidence.Provider != "xai" || evidence.Code != usage.ProviderUsageCodeXAIFree {
		return nil
	}
	if evidence.Kind != "" && evidence.Kind != usage.ProviderUsageKindIncludedFree {
		return nil
	}
	if evidence.State != "" && evidence.State != usage.ProviderUsageStateExhausted {
		return nil
	}
	evidence.Kind = usage.ProviderUsageKindIncludedFree
	evidence.State = usage.ProviderUsageStateExhausted
	if evidence.Unit != "tokens" {
		evidence.Unit = ""
	}
	if evidence.WindowKind != usage.ProviderUsageWindowRolling24H {
		evidence.WindowKind = ""
	}
	if evidence.Source != usage.ProviderUsageSourceBody {
		evidence.Source = ""
	}
	if evidence.RecoverAtMS != recoverAtMS {
		evidence.RecoverAtMS = 0
		evidence.RecoverAtEstimated = false
	}
	return evidence
}
