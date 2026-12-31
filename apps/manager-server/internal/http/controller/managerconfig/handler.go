package managerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/requestbody"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/response"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

const (
	MaxPutBodyBytes                int64 = 64 << 10
	MaxPatchBodyBytes              int64 = 16 << 10
	invalidManagerConfigPatchError       = "exactly one of enabled, collector, retention, or codexInspection is required"
)

type Handler struct {
	App *app.Context
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !h.authorizeRead(w, r) {
			return
		}
		CloseUnreadBody(w, r)
		result, err := h.App.ManagerConfigService.Get(r.Context())
		if err != nil {
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		response.JSON(w, http.StatusOK, result)
	case http.MethodPut:
		ok, err := h.App.AdminAuthService.VerifySubmittedExternalConfigHeader(
			r.Context(),
			r.Header.Get("Authorization"),
			store.ManagerConfig{},
		)
		if err != nil {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
			return
		}
		if HasUnsupportedContentEncoding(r.Header) {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusUnsupportedMediaType, errors.New("unsupported content encoding"))
			return
		}
		if r.ContentLength > MaxPutBodyBytes {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusRequestEntityTooLarge, errors.New("request body is too large"))
			return
		}
		var req struct {
			Config store.ManagerConfig `json:"config"`
		}
		bodyReader := r.Body
		if bodyReader == nil {
			bodyReader = http.NoBody
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(requestbody.UnwrapRootResponseWriter(w), bodyReader, MaxPutBodyBytes))
		if readErr != nil || !utf8.Valid(body) {
			status := http.StatusBadRequest
			if readErr != nil {
				CloseUnreadBody(w, r)
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					status = http.StatusRequestEntityTooLarge
				}
			} else {
				readErr = errors.New("invalid request body")
			}
			response.Error(w, status, readErr)
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		if err := decoder.Decode(&req); err != nil {
			response.Error(w, http.StatusBadRequest, err)
			return
		}
		if _, err := decoder.Token(); err != io.EOF {
			response.Error(w, http.StatusBadRequest, errors.New("unexpected trailing request data"))
			return
		}
		result, err := h.App.ManagerConfigService.Update(r.Context(), req.Config)
		if err != nil {
			response.Error(w, response.ManagerConfigErrorStatus(err), err)
			return
		}
		response.JSON(w, http.StatusOK, result)
	case http.MethodPatch:
		// Each PATCH applies one narrow configuration action — request-monitoring
		// switch, collector tuning, retention policy, or codex inspection — so
		// callers never mix independent side effects or overwrite fields they do not own.
		ok, err := h.App.AdminAuthService.VerifyHeader(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
			return
		}
		if HasUnsupportedContentEncoding(r.Header) {
			CloseUnreadBody(w, r)
			response.Error(w, http.StatusUnsupportedMediaType, errors.New("unsupported content encoding"))
			return
		}
		req, err := decodeManagerConfigPatchRequest(w, r)
		if err != nil {
			response.Error(w, http.StatusBadRequest, errors.New(invalidManagerConfigPatchError))
			return
		}
		var result any
		switch {
		case req.Enabled != nil:
			result, err = h.App.ManagerConfigService.SetCollectorEnabled(r.Context(), *req.Enabled)
		case req.Collector != nil:
			result, err = h.App.ManagerConfigService.PatchCollector(r.Context(), *req.Collector)
		case req.Retention != nil:
			result, err = h.App.ManagerConfigService.PatchRetention(r.Context(), *req.Retention)
		default:
			result, err = h.App.ManagerConfigService.PatchCodexInspection(r.Context(), *req.CodexInspection)
		}
		if err != nil {
			response.Error(w, response.ManagerConfigErrorStatus(err), err)
			return
		}
		response.JSON(w, http.StatusOK, result)
	default:
		CloseUnreadBody(w, r)
		response.MethodNotAllowed(w)
	}
}

type managerConfigPatchRequest struct {
	Enabled         *bool
	Collector       *store.ManagerCollectorPatch
	Retention       *store.ManagerRetentionPatch
	CodexInspection *store.ManagerCodexInspectionPatch
}

func CloseUnreadBody(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil || r.Body == nil || r.Body == http.NoBody || (r.ContentLength == 0 && len(r.TransferEncoding) == 0) {
		return
	}
	if !r.ProtoAtLeast(2, 0) {
		w.Header().Set("Connection", "close")
	}
	if rootW := requestbody.UnwrapRootResponseWriter(w); rootW != nil {
		_ = http.NewResponseController(rootW).SetReadDeadline(time.Unix(1, 0))
	}
}

func HasUnsupportedContentEncoding(header http.Header) bool {
	if len(header) == 0 {
		return false
	}
	for key, values := range header {
		if !strings.EqualFold(key, "Connection") {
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
	for key, values := range header {
		if !strings.EqualFold(key, "Content-Encoding") {
			continue
		}
		if len(values) == 0 {
			return true
		}
		for _, raw := range values {
			if strings.TrimSpace(raw) == "" {
				return true
			}
			for _, part := range strings.Split(raw, ",") {
				token := strings.TrimSpace(part)
				if token == "" || !strings.EqualFold(token, "identity") {
					return true
				}
			}
		}
	}
	return false
}

func decodeManagerConfigPatchRequest(w http.ResponseWriter, r *http.Request) (managerConfigPatchRequest, error) {
	invalidErr := errors.New(invalidManagerConfigPatchError)
	if r.ContentLength > MaxPatchBodyBytes {
		CloseUnreadBody(w, r)
		return managerConfigPatchRequest{}, invalidErr
	}
	bodyReader := r.Body
	if bodyReader == nil {
		bodyReader = http.NoBody
	}
	body, err := io.ReadAll(http.MaxBytesReader(requestbody.UnwrapRootResponseWriter(w), bodyReader, MaxPatchBodyBytes))
	if err != nil || !utf8.Valid(body) {
		if err != nil {
			CloseUnreadBody(w, r)
		}
		return managerConfigPatchRequest{}, invalidErr
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return managerConfigPatchRequest{}, invalidErr
	}
	seen := make(map[string]bool, 4)
	var req managerConfigPatchRequest
	for decoder.More() {
		keyToken, err := decoder.Token()
		field, ok := keyToken.(string)
		if err != nil || !ok || seen[field] {
			return managerConfigPatchRequest{}, invalidErr
		}
		seen[field] = true
		switch field {
		case "enabled":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return managerConfigPatchRequest{}, invalidErr
			}
			req.Enabled = &val
		case "collector":
			patch, ok := decodeCollectorPatchObject(decoder)
			if !ok || patch.IsEmpty() {
				return managerConfigPatchRequest{}, invalidErr
			}
			req.Collector = &patch
		case "retention":
			patch, ok := decodeRetentionPatchObject(decoder)
			if !ok || patch.IsEmpty() {
				return managerConfigPatchRequest{}, invalidErr
			}
			req.Retention = &patch
		case "codexInspection":
			patch, ok := decodeCodexInspectionObject(decoder)
			if !ok || patch.IsEmpty() {
				return managerConfigPatchRequest{}, invalidErr
			}
			req.CodexInspection = &patch
		default:
			return managerConfigPatchRequest{}, invalidErr
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return managerConfigPatchRequest{}, invalidErr
	}
	if _, err := decoder.Token(); err != io.EOF {
		return managerConfigPatchRequest{}, invalidErr
	}
	if len(seen) != 1 {
		return managerConfigPatchRequest{}, invalidErr
	}
	return req, nil
}

func decodeCollectorPatchObject(decoder *json.Decoder) (store.ManagerCollectorPatch, bool) {
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return store.ManagerCollectorPatch{}, false
	}
	seen := make(map[string]bool, 7)
	var patch store.ManagerCollectorPatch
	for decoder.More() {
		keyToken, err := decoder.Token()
		field, ok := keyToken.(string)
		if err != nil || !ok || seen[field] {
			return store.ManagerCollectorPatch{}, false
		}
		seen[field] = true
		switch field {
		case "collectorMode":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.CollectorMode = &val
		case "queue":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.Queue = &val
		case "popSide":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.PopSide = &val
		case "batchSize":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.BatchSize = &val
		case "pollIntervalMs":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.PollIntervalMS = &val
		case "queryLimit":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.QueryLimit = &val
		case "tlsSkipVerify":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return store.ManagerCollectorPatch{}, false
			}
			patch.TLSSkipVerify = &val
		default:
			return store.ManagerCollectorPatch{}, false
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return store.ManagerCollectorPatch{}, false
	}
	return patch, len(seen) > 0
}

func decodeRetentionPatchObject(decoder *json.Decoder) (store.ManagerRetentionPatch, bool) {
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return store.ManagerRetentionPatch{}, false
	}
	seen := make(map[string]bool, 2)
	var patch store.ManagerRetentionPatch
	for decoder.More() {
		keyToken, err := decoder.Token()
		field, ok := keyToken.(string)
		if err != nil || !ok || seen[field] {
			return store.ManagerRetentionPatch{}, false
		}
		seen[field] = true
		switch field {
		case "enabled":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return store.ManagerRetentionPatch{}, false
			}
			patch.Enabled = &val
		case "retentionDays":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerRetentionPatch{}, false
			}
			patch.RetentionDays = &val
		default:
			return store.ManagerRetentionPatch{}, false
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return store.ManagerRetentionPatch{}, false
	}
	return patch, len(seen) > 0
}

func decodeCodexInspectionObject(decoder *json.Decoder) (store.ManagerCodexInspectionPatch, bool) {
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return store.ManagerCodexInspectionPatch{}, false
	}
	seen := make(map[string]bool, 18)
	var patch store.ManagerCodexInspectionPatch
	for decoder.More() {
		keyToken, err := decoder.Token()
		field, ok := keyToken.(string)
		if err != nil || !ok || seen[field] {
			return store.ManagerCodexInspectionPatch{}, false
		}
		seen[field] = true
		switch field {
		case "enabled":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.Enabled = &val
		case "schedule":
			schedule, ok := decodeCodexInspectionScheduleObject(decoder)
			if !ok || schedule.IsEmpty() {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.Schedule = &schedule
		case "targetTypes":
			val, ok := decodeJSONStringSlice(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.TargetTypes = &val
		case "targetType":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.TargetType = &val
		case "workers":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.Workers = &val
		case "deleteWorkers":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.DeleteWorkers = &val
		case "timeout":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.Timeout = &val
		case "retries":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.Retries = &val
		case "userAgent":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.UserAgent = &val
		case "xaiInferenceUserAgent":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.XAIInferenceUserAgent = &val
		case "xaiInferenceEnabled":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.XAIInferenceEnabled = &val
		case "xaiInferenceModel":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.XAIInferenceModel = &val
		case "xaiInferencePrompt":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.XAIInferencePrompt = &val
		case "usedPercentThreshold":
			val, ok := decodeJSONFloat64(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.UsedPercentThreshold = &val
		case "quotaWindowMode":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.QuotaWindowMode = &val
		case "sampleSize":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.SampleSize = &val
		case "autoActionMode":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.AutoActionMode = &val
		case "autoRecoverEnabled":
			val, ok := decodeJSONBool(decoder)
			if !ok {
				return store.ManagerCodexInspectionPatch{}, false
			}
			patch.AutoRecoverEnabled = &val
		default:
			return store.ManagerCodexInspectionPatch{}, false
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return store.ManagerCodexInspectionPatch{}, false
	}
	return patch, len(seen) > 0 && !patch.IsEmpty()
}

func decodeCodexInspectionScheduleObject(decoder *json.Decoder) (store.ManagerCodexInspectionSchedulePatch, bool) {
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return store.ManagerCodexInspectionSchedulePatch{}, false
	}
	seen := make(map[string]bool, 4)
	var schedule store.ManagerCodexInspectionSchedulePatch
	for decoder.More() {
		keyToken, err := decoder.Token()
		field, ok := keyToken.(string)
		if err != nil || !ok || seen[field] {
			return store.ManagerCodexInspectionSchedulePatch{}, false
		}
		seen[field] = true
		switch field {
		case "mode":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionSchedulePatch{}, false
			}
			schedule.Mode = &val
		case "timePoints":
			val, ok := decodeJSONStringSlice(decoder)
			if !ok {
				return store.ManagerCodexInspectionSchedulePatch{}, false
			}
			schedule.TimePoints = &val
		case "intervalMinutes":
			val, ok := decodeJSONInt(decoder)
			if !ok {
				return store.ManagerCodexInspectionSchedulePatch{}, false
			}
			schedule.IntervalMinutes = &val
		case "timeZone":
			val, ok := decodeJSONString(decoder)
			if !ok {
				return store.ManagerCodexInspectionSchedulePatch{}, false
			}
			schedule.TimeZone = &val
		default:
			return store.ManagerCodexInspectionSchedulePatch{}, false
		}
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') {
		return store.ManagerCodexInspectionSchedulePatch{}, false
	}
	return schedule, len(seen) > 0
}

func decodeJSONStringSlice(decoder *json.Decoder) ([]string, bool) {
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('[') {
		return nil, false
	}
	values := make([]string, 0)
	for decoder.More() {
		val, ok := decodeJSONString(decoder)
		if !ok {
			return nil, false
		}
		values = append(values, val)
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim(']') {
		return nil, false
	}
	return values, true
}

func decodeJSONFloat64(decoder *json.Decoder) (float64, bool) {
	token, err := decoder.Token()
	if err != nil {
		return 0, false
	}
	num, ok := token.(json.Number)
	if !ok {
		return 0, false
	}
	val, err := strconv.ParseFloat(num.String(), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	return val, true
}

func decodeJSONBool(decoder *json.Decoder) (bool, bool) {
	token, err := decoder.Token()
	if err != nil {
		return false, false
	}
	val, ok := token.(bool)
	return val, ok
}

func decodeJSONString(decoder *json.Decoder) (string, bool) {
	token, err := decoder.Token()
	if err != nil {
		return "", false
	}
	val, ok := token.(string)
	return val, ok
}

func decodeJSONInt(decoder *json.Decoder) (int, bool) {
	token, err := decoder.Token()
	if err != nil {
		return 0, false
	}
	num, ok := token.(json.Number)
	if !ok {
		return 0, false
	}
	val, err := strconv.Atoi(num.String())
	if err != nil {
		return 0, false
	}
	return val, true
}

func (h *Handler) authorizeRead(w http.ResponseWriter, r *http.Request) bool {
	ok, err := h.App.AdminAuthService.VerifyPanelHeader(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		CloseUnreadBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if ok {
		return true
	}
	setup, setupOK, err := h.App.ManagerConfigService.ResolveSetup(r.Context())
	if err != nil {
		CloseUnreadBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if !setupOK || setup.ManagementKey == "" {
		return true
	}
	CloseUnreadBody(w, r)
	response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
	return false
}

// CPAConnection dispatches the Manager-local `/v0/management/cpa-connection`
// family so no subpath can fall through to the CPA proxy catch-all with the
// saved management key. The only supported endpoint is the strict validation
// route; unknown subpaths answer a local 404 and disallowed methods a 405, both
// after panel authorization so the family never reports its shape to an
// unauthenticated caller.
func (h *Handler) CPAConnection(w http.ResponseWriter, r *http.Request) {
	if strings.TrimRight(r.URL.Path, "/") != "/v0/management/cpa-connection/validate" {
		if !middleware.AuthorizePanel(w, r, h.App.AdminAuthService) {
			return
		}
		CloseUnreadBody(w, r)
		response.Error(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	h.ValidateCPAConnection(w, r)
}

// ValidateCPAConnection is the strict server-side CPA connection validation
// endpoint used by the installer after a connection import. It requires CPAMP
// admin auth, ignores any client-supplied CPA Management Key, resolves the
// connection Manager Server actually uses, and propagates every CPA upstream
// failure (auth, network, 5xx) as a non-2xx response so the installer fails
// closed instead of committing a migration on a false positive.
func (h *Handler) ValidateCPAConnection(w http.ResponseWriter, r *http.Request) {
	// Authorize before inspecting the method so an unauthenticated caller gets
	// the same 401 as the unknown subpaths and cannot probe supported methods.
	ok, err := h.App.AdminAuthService.VerifyHeader(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		CloseUnreadBody(w, r)
		response.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		CloseUnreadBody(w, r)
		response.Error(w, http.StatusUnauthorized, errors.New("invalid admin key"))
		return
	}
	if r.Method != http.MethodPost {
		CloseUnreadBody(w, r)
		response.MethodNotAllowed(w)
		return
	}
	CloseUnreadBody(w, r)
	result, err := h.App.ManagerConfigService.ValidateCPAConnection(r.Context())
	if err != nil {
		response.Error(w, http.StatusBadGateway, err)
		return
	}
	if !result.Configured {
		response.Error(w, http.StatusConflict, errors.New("CPA connection is not configured"))
		return
	}
	response.JSON(w, http.StatusOK, result)
}
