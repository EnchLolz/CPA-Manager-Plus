package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestUsageMetricsRoutes(t *testing.T) {
	f := newSharedFixture(t)
	const path = "/v0/management/usage-metrics"
	for _, tc := range []struct {
		method, path, key string
		status            int
	}{
		{"GET", path + "?from_ms=1778000000000&to_ms=1778003600000", "wrong", http.StatusUnauthorized},
		{"GET", path + "/live", "wrong", http.StatusUnauthorized},
		{"POST", path + "/live", testutil.AdminKey, http.StatusMethodNotAllowed},
		{"GET", path, testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "?from_ms=2&to_ms=1", testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "?from_ms=1&to_ms=2&granularity=week", testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "?from_ms=1&to_ms=2&time_zone=Nowhere/City", testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "?from_ms=1778000000000&to_ms=1778086400000&granularity=day&time_zone=America/Los_Angeles", testutil.AdminKey, http.StatusOK},
		{"GET", path + "/live", testutil.AdminKey, http.StatusOK},
		{"GET", path + "/activity?from_ms=1778000000000&to_ms=1778086400000", "wrong", http.StatusUnauthorized},
		{"GET", path + "/activity?from_ms=2&to_ms=1", testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "/activity?from_ms=1778000000000&to_ms=1778086400000", testutil.AdminKey, http.StatusOK},
		{"GET", path + "/failures?from_ms=1778000000000&to_ms=1778086400000", "wrong", http.StatusUnauthorized},
		{"GET", path + "/failures?from_ms=2&to_ms=1", testutil.AdminKey, http.StatusBadRequest},
		{"GET", path + "/failures?from_ms=1778000000000&to_ms=1778086400000", testutil.AdminKey, http.StatusOK},
	} {
		status, body := f.request(t, tc.method, tc.path, tc.key, "")
		if status != tc.status {
			t.Errorf("%s %s: status %d, want %d: %s", tc.method, tc.path, status, tc.status, body)
		}
		if status != http.StatusOK {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatal(err)
		}
		// An empty range must encode as a list, never null.
		for _, key := range []string{"rows", "accounts", "hours", "reasons"} {
			if value, ok := decoded[key]; ok && value == nil {
				t.Errorf("%s: %s is null", tc.path, key)
			}
		}
	}
}
