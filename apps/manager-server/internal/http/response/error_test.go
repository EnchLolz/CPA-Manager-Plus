package response

import (
	"errors"
	"net/http"
	"testing"
)

func TestManagerConfigErrorStatusAndCodeExternalGuards(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "credential gate wait cancelled",
			err:        errors.New("external credential gate wait cancelled"),
			wantStatus: 499,
			wantCode:   "external_credential_wait_cancelled",
		},
		{
			name:       "external target moved",
			err:        errors.New("external cpa target moved"),
			wantStatus: http.StatusConflict,
			wantCode:   "external_target_moved",
		},
		{
			name:       "external version unsupported",
			err:        errors.New("external cpa version unsupported"),
			wantStatus: http.StatusConflict,
			wantCode:   "external_cpa_version_unsupported",
		},
		{
			name:       "external authority unavailable",
			err:        errors.New("external cpa authority unavailable"),
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "external_cpa_authority_unavailable",
		},
		{
			name:       "external rejection state unavailable",
			err:        errors.New("external cpa rejection state unavailable"),
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "external_cpa_authority_unavailable",
		},
		{
			name:       "collector probe snapshot stale",
			err:        errors.New("collector retention probe snapshot is stale"),
			wantStatus: http.StatusConflict,
			wantCode:   "collector_probe_stale",
		},
		{
			name:       "poll interval exceeds retention",
			err:        errors.New("pollIntervalMs must be less than or equal to CPA redis-usage-queue-retention-seconds (10000ms)"),
			wantStatus: http.StatusBadRequest,
			wantCode:   "poll_interval_exceeds_retention",
		},
		{
			name:       "management api config failed",
			err:        errors.New("management API config request failed: 500"),
			wantStatus: http.StatusBadGateway,
			wantCode:   "management_api_config_failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ManagerConfigErrorStatus(tc.err); got != tc.wantStatus {
				t.Fatalf("ManagerConfigErrorStatus(%v) = %d, want %d", tc.err, got, tc.wantStatus)
			}
			if got := UsageServiceErrorCode(tc.err); got != tc.wantCode {
				t.Fatalf("UsageServiceErrorCode(%v) = %q, want %q", tc.err, got, tc.wantCode)
			}
		})
	}
}
