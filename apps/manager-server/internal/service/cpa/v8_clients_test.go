package cpa

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// v8OnlyCPAServer serves only the v8 management surface; every /v0/management
// route answers 404, matching a CPA that has removed the built-in v0 routes.
type v8OnlyCPAServer struct {
	t         *testing.T
	server    *httptest.Server
	mu        sync.Mutex
	requests  []string
	config    string
	stats     bool
	version   string
	status    int
	statsCode int
}

func newV8OnlyCPAServer(t *testing.T, config string) *v8OnlyCPAServer {
	t.Helper()
	s := &v8OnlyCPAServer{t: t, config: config, version: "v8.1.29"}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *v8OnlyCPAServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/v0/management/") {
		http.NotFound(w, r)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	switch {
	case r.URL.Path == "/v8/management/config" && r.Method == http.MethodGet:
		w.Header().Set("X-CPA-Version", s.version)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, s.config)
	case r.URL.Path == "/v8/management/config/observability/usage/usage-statistics-enabled":
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			if s.stats {
				_, _ = io.WriteString(w, "true")
			} else {
				_, _ = io.WriteString(w, "false")
			}
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			trimmed := strings.TrimSpace(string(body))
			if trimmed != "true" && trimmed != "false" {
				s.t.Errorf("v8 usage-statistics PUT body = %q, want a direct JSON boolean", trimmed)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			s.mu.Lock()
			s.stats = trimmed == "true"
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ok","config-version":8,"server-id":"server-1"}`)
		default:
			http.NotFound(w, r)
		}
	case r.URL.Path == "/v8/management/config/access/api-keys" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `["key-1","key-2"]`)
	default:
		http.NotFound(w, r)
	}
}

func (s *v8OnlyCPAServer) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.requests))
	copy(out, s.requests)
	return out
}

func TestV8OnlyManagementConfigReadsNeverTouchV0(t *testing.T) {
	const configBody = `{"config-version":8,"server":{"port":8317},"access":{"api-keys":["key-1"]},"requests":{"proxy-url":"http://proxy.example:8080"},"observability":{"usage":{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":42}}}`
	srv := newV8OnlyCPAServer(t, configBody)

	version, err := ObserveManagementAPI(context.Background(), srv.server.URL, "management-key")
	if err != nil || version != "v8.1.29" {
		t.Fatalf("ObserveManagementAPI() = (%q, %v), want (v8.1.29, nil)", version, err)
	}
	cfg, err := FetchManagementConfig(context.Background(), srv.server.URL, "management-key")
	if err != nil {
		t.Fatalf("FetchManagementConfig() error = %v", err)
	}
	if !cfg.HasUsageStatisticsEnabled || !cfg.UsageStatisticsEnabled || cfg.RedisUsageQueueRetentionSeconds != 42 || cfg.ProxyURL != "http://proxy.example:8080" {
		t.Fatalf("FetchManagementConfig() = %+v", cfg)
	}
	usageCfg, err := ObserveUsageAuthorityConfig(context.Background(), srv.server.URL, "management-key")
	if err != nil || !usageCfg.RetentionVerified || usageCfg.RedisUsageQueueRetentionSeconds != 42 || !usageCfg.UsageStatisticsEnabled {
		t.Fatalf("ObserveUsageAuthorityConfig() = (%+v, %v)", usageCfg, err)
	}
	report, authorityCfg, err := ObserveExternalUsageAuthority(context.Background(), srv.server.URL, "management-key")
	if err != nil || report.Support != VersionSupportSupported || authorityCfg.RedisUsageQueueRetentionSeconds != 42 {
		t.Fatalf("ObserveExternalUsageAuthority() = (%+v, %+v, %v)", report, authorityCfg, err)
	}
	for _, path := range srv.paths() {
		if strings.Contains(path, "/v0/management") {
			t.Fatalf("v0 management path requested: %q", path)
		}
	}
}

func TestV8OnlyUsageStatisticsSwitchUsesDirectBooleanAndNeverTouchesV0(t *testing.T) {
	srv := newV8OnlyCPAServer(t, `{"config-version":8,"server":{"port":8317},"access":{"api-keys":["key-1"]},"observability":{"usage":{"usage-statistics-enabled":false}}}`)

	enabled, err := FetchExternalUsageStatistics(context.Background(), srv.server.URL, "management-key")
	if err != nil || enabled {
		t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (false, nil)", enabled, err)
	}
	if err := SetUsageStatisticsEnabled(context.Background(), srv.server.URL, "management-key", true); err != nil {
		t.Fatalf("SetUsageStatisticsEnabled() error = %v", err)
	}
	if err := SetExternalUsageStatistics(context.Background(), srv.server.URL, "management-key", false); err != nil {
		t.Fatalf("SetExternalUsageStatistics() error = %v", err)
	}
	enabled, err = FetchExternalUsageStatistics(context.Background(), srv.server.URL, "management-key")
	if err != nil || enabled {
		t.Fatalf("FetchExternalUsageStatistics() after disable = (%v, %v), want (false, nil)", enabled, err)
	}
	for _, path := range srv.paths() {
		if strings.Contains(path, "/v0/management") {
			t.Fatalf("v0 management path requested: %q", path)
		}
	}
}

func TestLegacyUsageStatisticsFallbackOnlyOn404Or405(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			var gotBody string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/v8/management/config/observability/usage/usage-statistics-enabled":
					w.WriteHeader(status)
				case "/v0/management/usage-statistics-enabled":
					if r.Method == http.MethodPut {
						body, _ := io.ReadAll(r.Body)
						gotBody = strings.TrimSpace(string(body))
						_, _ = io.WriteString(w, `{"ok":true}`)
						return
					}
					_, _ = io.WriteString(w, `{"usage-statistics-enabled":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			enabled, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key")
			if err != nil || !enabled {
				t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (true, nil)", enabled, err)
			}
			if err := SetExternalUsageStatistics(context.Background(), server.URL, "management-key", true); err != nil {
				t.Fatalf("SetExternalUsageStatistics() error = %v", err)
			}
			if gotBody != `{"value":true}` {
				t.Fatalf("legacy PUT body = %q, want the legacy value envelope", gotBody)
			}
			want := []string{
				"GET /v8/management/config/observability/usage/usage-statistics-enabled",
				"GET /v0/management/usage-statistics-enabled",
				"PUT /v8/management/config/observability/usage/usage-statistics-enabled",
				"PUT /v0/management/usage-statistics-enabled",
			}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}
		})
	}
}

func TestV8OnlyUsageStatisticsAuthRefusalDoesNotFallBack(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	if _, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key"); !errors.Is(err, ErrManagementRejected) {
		t.Fatalf("fetch error = %v, want ErrManagementRejected", err)
	}
	if err := SetExternalUsageStatistics(context.Background(), server.URL, "management-key", true); !errors.Is(err, ErrManagementRejected) {
		t.Fatalf("write error = %v, want ErrManagementRejected", err)
	}
	want := []string{
		"GET /v8/management/config/observability/usage/usage-statistics-enabled",
		"PUT /v8/management/config/observability/usage/usage-statistics-enabled",
	}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestParseExternalUsageStatisticsPayloadDirectAndLegacyShapes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		want    bool
		wantErr bool
	}{
		{name: "v8 direct true", body: `true`, want: true},
		{name: "v8 direct false", body: ` false `, want: false},
		{name: "legacy object", body: `{"usage-statistics-enabled":true}`, want: true},
		{name: "legacy camel", body: `{"usageStatisticsEnabled":"off"}`, want: false},
		{name: "number is rejected", body: `1`, wantErr: true},
		{name: "string is rejected", body: `"true"`, wantErr: true},
		{name: "null is rejected", body: `null`, wantErr: true},
		{name: "empty is rejected", body: ` `, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseExternalUsageStatisticsPayload([]byte(tc.body))
			if tc.wantErr {
				if !errors.Is(err, ErrProofUnavailable) {
					t.Fatalf("error = %v, want ErrProofUnavailable", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got = (%v, %v), want (%v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestV8OnlyConfigReadsFallbackOn404ButNotOnAuthRefusal(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v8/management/config":
			http.NotFound(w, r)
		case "/v0/management/config":
			_, _ = io.WriteString(w, `{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":30}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	cfg, err := FetchManagementConfig(context.Background(), server.URL, "management-key")
	if err != nil || cfg.RedisUsageQueueRetentionSeconds != 30 {
		t.Fatalf("FetchManagementConfig() = (%+v, %v)", cfg, err)
	}
	want := []string{"/v8/management/config", "/v0/management/config"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}

	paths = nil
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(unauthorized.Close)
	if _, err := FetchManagementConfig(context.Background(), unauthorized.URL, "management-key"); err == nil {
		t.Fatal("FetchManagementConfig() on 401 error = nil")
	}
	if strings.Join(paths, ",") != "/v8/management/config" {
		t.Fatalf("paths on 401 = %v, want only the v8 path", paths)
	}
}

func TestFetchAPIKeysV8DirectArrayNeverTouchesV0(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/v8/management/config/access/api-keys" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `[" key-1 ","key-2","key-1"]`)
	}))
	t.Cleanup(server.Close)

	keys, err := FetchAPIKeys(context.Background(), server.URL, "management-key")
	if err != nil {
		t.Fatalf("FetchAPIKeys() error = %v", err)
	}
	if len(keys) != 2 || keys[0] != "key-1" || keys[1] != "key-2" {
		t.Fatalf("keys = %v", keys)
	}
	if strings.Join(paths, ",") != "/v8/management/config/access/api-keys" {
		t.Fatalf("paths = %v, want only the v8 path", paths)
	}
}

func TestV8HeaderObserverHoldsGateOnIntermediate404AndReleasesOnlyOnFinalResponse(t *testing.T) {
	type observedStatus struct {
		status  int
		release bool
	}

	runWithObserver := func(keepHold bool, fn func(context.Context) error) ([]observedStatus, error) {
		var mu sync.Mutex
		var got []observedStatus
		ctx := WithExternalHeaderObserver(context.Background(), func(statusCode int, releaseGate bool) {
			mu.Lock()
			got = append(got, observedStatus{status: statusCode, release: releaseGate})
			mu.Unlock()
		})
		if keepHold {
			ctx = WithoutExternalHeaderRelease(ctx)
		}
		err := fn(ctx)
		mu.Lock()
		defer mu.Unlock()
		return append([]observedStatus(nil), got...), err
	}

	for _, finalStatus := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden} {
		t.Run("final_status_"+http.StatusText(finalStatus), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasPrefix(r.URL.Path, "/v8/management/"):
					http.NotFound(w, r)
				case strings.HasPrefix(r.URL.Path, "/v0/management/"):
					if finalStatus != http.StatusOK {
						w.WriteHeader(finalStatus)
						return
					}
					w.Header().Set("X-CPA-Version", "v7.2.130")
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/v0/management/config":
						_, _ = io.WriteString(w, `{"usage-statistics-enabled":true,"redis-usage-queue-retention-seconds":60}`)
					case "/v0/management/usage-statistics-enabled":
						if r.Method == http.MethodPut {
							_, _ = io.WriteString(w, `{"ok":true}`)
						} else {
							_, _ = io.WriteString(w, `{"usage-statistics-enabled":true}`)
						}
					default:
						http.NotFound(w, r)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			want := []observedStatus{
				{status: http.StatusNotFound, release: false},
				{status: finalStatus, release: true},
			}

			ops := []struct {
				name string
				call func(context.Context) error
			}{
				{"ObserveManagementAPI", func(ctx context.Context) error {
					_, err := ObserveManagementAPI(ctx, server.URL, "management-key")
					return err
				}},
				{"FetchManagementConfig", func(ctx context.Context) error {
					_, err := FetchManagementConfig(ctx, server.URL, "management-key")
					return err
				}},
				{"ObserveUsageAuthorityConfig", func(ctx context.Context) error {
					_, err := ObserveUsageAuthorityConfig(ctx, server.URL, "management-key")
					return err
				}},
				{"ObserveExternalUsageAuthority", func(ctx context.Context) error {
					_, _, err := ObserveExternalUsageAuthority(ctx, server.URL, "management-key")
					return err
				}},
				{"FetchExternalUsageStatistics", func(ctx context.Context) error {
					_, err := FetchExternalUsageStatistics(ctx, server.URL, "management-key")
					return err
				}},
				{"SetExternalUsageStatistics", func(ctx context.Context) error {
					return SetExternalUsageStatistics(ctx, server.URL, "management-key", true)
				}},
			}

			for _, op := range ops {
				t.Run(op.name, func(t *testing.T) {
					got, err := runWithObserver(false, op.call)
					if finalStatus == http.StatusOK && err != nil {
						t.Fatalf("unexpected error = %v", err)
					}
					if finalStatus == http.StatusUnauthorized && !errors.Is(err, ErrManagementRejected) {
						t.Fatalf("err = %v, want ErrManagementRejected", err)
					}
					if finalStatus == http.StatusForbidden && !errors.Is(err, ErrManagementClientForbidden) {
						t.Fatalf("err = %v, want ErrManagementClientForbidden", err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("observed = %+v, want %+v", got, want)
					}

					if finalStatus == http.StatusOK {
						held, err := runWithObserver(true, op.call)
						if err != nil {
							t.Fatalf("held unexpected error = %v", err)
						}
						wantHeld := []observedStatus{
							{status: http.StatusNotFound, release: false},
							{status: http.StatusOK, release: false},
						}
						if !reflect.DeepEqual(held, wantHeld) {
							t.Fatalf("held observed = %+v, want %+v", held, wantHeld)
						}
					}
				})
			}
		})
	}
}

func TestV8OmittedConfigLeavesCorroborateViaFullConfigWithoutTouchingV0(t *testing.T) {
	var v0Calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			v0Calls++
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-CPA-Version", "v8.1.29")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/config/observability/usage/usage-statistics-enabled",
			"/v8/management/config/access/api-keys":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
		case "/v8/management/config":
			_, _ = io.WriteString(w, `{"config-version":8,"server":{"port":8317},"oauth":{"auth-dir":"auths"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	type observedStatus struct {
		status  int
		release bool
	}
	var observed []observedStatus
	ctx := WithExternalHeaderObserver(context.Background(), func(statusCode int, releaseGate bool) {
		observed = append(observed, observedStatus{status: statusCode, release: releaseGate})
	})

	enabled, err := FetchExternalUsageStatistics(ctx, server.URL, "management-key")
	if err != nil || enabled {
		t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (false, nil)", enabled, err)
	}
	wantUsageObs := []observedStatus{{status: http.StatusNotFound, release: false}, {status: http.StatusOK, release: true}}
	if !reflect.DeepEqual(observed, wantUsageObs) {
		t.Fatalf("usage observed = %+v, want %+v", observed, wantUsageObs)
	}

	observed = nil
	keys, err := FetchAPIKeys(ctx, server.URL, "management-key")
	if err != nil || len(keys) != 0 {
		t.Fatalf("FetchAPIKeys() = (%v, %v), want ([], nil)", keys, err)
	}
	if !reflect.DeepEqual(observed, wantUsageObs) {
		t.Fatalf("api-keys observed = %+v, want %+v", observed, wantUsageObs)
	}
	if v0Calls != 0 {
		t.Fatalf("v0Calls = %d, want 0", v0Calls)
	}
}

func TestSetUsageStatisticsEnabledFallbackBodyAndRefusal(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run("fallback_"+http.StatusText(status), func(t *testing.T) {
			var paths []string
			var legacyBody string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/v8/management/config/observability/usage/usage-statistics-enabled":
					w.WriteHeader(status)
				case "/v0/management/usage-statistics-enabled":
					body, _ := io.ReadAll(r.Body)
					legacyBody = strings.TrimSpace(string(body))
					_, _ = io.WriteString(w, `{"ok":true}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			if err := SetUsageStatisticsEnabled(context.Background(), server.URL, "management-key", true); err != nil {
				t.Fatalf("SetUsageStatisticsEnabled() error = %v", err)
			}
			if legacyBody != `{"value":true}` {
				t.Fatalf("legacyBody = %q, want {\"value\":true}", legacyBody)
			}
			want := []string{
				"PUT /v8/management/config/observability/usage/usage-statistics-enabled",
				"PUT /v0/management/usage-statistics-enabled",
			}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}
		})
	}

	for _, refusal := range []struct {
		code    int
		wantSub string
		wantExt error
	}{
		{http.StatusUnauthorized, "401", ErrManagementRejected},
		{http.StatusForbidden, "403", ErrManagementClientForbidden},
	} {
		t.Run("v8_refusal_"+http.StatusText(refusal.code), func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				w.WriteHeader(refusal.code)
			}))
			t.Cleanup(server.Close)

			err := SetUsageStatisticsEnabled(context.Background(), server.URL, "management-key", true)
			if err == nil || !strings.Contains(err.Error(), refusal.wantSub) {
				t.Fatalf("SetUsageStatisticsEnabled err = %v, want substring %q", err, refusal.wantSub)
			}
			if strings.Join(paths, ",") != "PUT /v8/management/config/observability/usage/usage-statistics-enabled" {
				t.Fatalf("paths = %v, want only v8 path", paths)
			}
		})

		t.Run("v0_fallback_refusal_"+http.StatusText(refusal.code), func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				if r.URL.Path == "/v8/management/config/observability/usage/usage-statistics-enabled" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(refusal.code)
			}))
			t.Cleanup(server.Close)

			err := SetUsageStatisticsEnabled(context.Background(), server.URL, "management-key", false)
			if err == nil || !strings.Contains(err.Error(), refusal.wantSub) {
				t.Fatalf("SetUsageStatisticsEnabled err = %v, want substring %q", err, refusal.wantSub)
			}
			want := []string{
				"PUT /v8/management/config/observability/usage/usage-statistics-enabled",
				"PUT /v0/management/usage-statistics-enabled",
			}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}

			paths = nil
			extErr := SetExternalUsageStatistics(context.Background(), server.URL, "management-key", false)
			if !errors.Is(extErr, refusal.wantExt) {
				t.Fatalf("SetExternalUsageStatistics err = %v, want %v", extErr, refusal.wantExt)
			}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("external paths = %v, want %v", paths, want)
			}
		})
	}
}

func TestV8OmittedConfigLeafCorroborationRequiresExactConfigVersion(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configBody string
	}{
		{name: "empty object", configBody: `{}`},
		{name: "status only", configBody: `{"status":"ok"}`},
		{name: "null config-version", configBody: `{"config-version":null}`},
		{name: "old config-version", configBody: `{"config-version":7}`},
		{name: "string config-version", configBody: `{"config-version":"8"}`},
		{name: "fractional config-version", configBody: `{"config-version":8.5}`},
		{name: "boolean config-version", configBody: `{"config-version":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v0Hits int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/v0/management/") {
					v0Hits++
					http.NotFound(w, r)
					return
				}
				w.Header().Set("X-CPA-Version", "v8.1.29")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v8/management/config/observability/usage/usage-statistics-enabled",
					"/v8/management/config/access/api-keys":
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error":"not_found"}`)
				case "/v8/management/config":
					_, _ = io.WriteString(w, tc.configBody)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			if enabled, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key"); !errors.Is(err, ErrProofUnavailable) || enabled {
				t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (false, ErrProofUnavailable)", enabled, err)
			}
			if _, err := FetchAPIKeys(context.Background(), server.URL, "management-key"); err == nil {
				t.Fatal("FetchAPIKeys() error = nil, want invalid config rejection")
			}
			if v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", v0Hits)
			}
		})
	}
}

func TestV8OmittedConfigLeafCorroborationAcceptsExactConfigVersion(t *testing.T) {
	for _, tc := range []struct {
		name        string
		configBody  string
		wantEnabled bool
	}{
		{
			name:        "omitted leaf defaults off",
			configBody:  `{"config-version":8}`,
			wantEnabled: false,
		},
		{
			name:        "direct true leaf",
			configBody:  `{"config-version":8,"usage-statistics-enabled":true}`,
			wantEnabled: true,
		},
		{
			name:        "nested true leaf",
			configBody:  `{"config-version":8,"observability":{"usage":{"usage-statistics-enabled":true}}}`,
			wantEnabled: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v0Hits int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/v0/management/") {
					v0Hits++
					http.NotFound(w, r)
					return
				}
				w.Header().Set("X-CPA-Version", "v8.1.29")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v8/management/config/observability/usage/usage-statistics-enabled",
					"/v8/management/config/access/api-keys":
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"error":"not_found"}`)
				case "/v8/management/config":
					_, _ = io.WriteString(w, tc.configBody)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			enabled, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key")
			if err != nil || enabled != tc.wantEnabled {
				t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (%v, nil)", enabled, err, tc.wantEnabled)
			}
			keys, err := FetchAPIKeys(context.Background(), server.URL, "management-key")
			if err != nil || len(keys) != 0 {
				t.Fatalf("FetchAPIKeys() = (%v, %v), want ([], nil)", keys, err)
			}
			if v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", v0Hits)
			}
		})
	}
}

func TestFetchExternalUsageStatisticsFullConfigUsesFullResponseLimit(t *testing.T) {
	configForSize := func(size int) string {
		const prefix = `{"config-version":8,"padding":"`
		const suffix = `"}`
		return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
	}
	serveConfig := func(t *testing.T, configBody string) (*httptest.Server, *int) {
		t.Helper()
		v0Hits := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v0/management/") {
				v0Hits++
				http.NotFound(w, r)
				return
			}
			w.Header().Set("X-CPA-Version", "v8.1.29")
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/config/observability/usage/usage-statistics-enabled":
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"not_found"}`)
			case "/v8/management/config":
				_, _ = io.WriteString(w, configBody)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		return server, &v0Hits
	}

	t.Run("over 64KiB config accepted", func(t *testing.T) {
		body := configForSize(100 << 10)
		if len(body) <= int(externalUsageStatisticsMaxBytes) || int64(len(body)) >= maxResponseBytes {
			t.Fatalf("test config size = %d, want between %d and %d", len(body), externalUsageStatisticsMaxBytes, maxResponseBytes)
		}
		server, v0Hits := serveConfig(t, body)
		enabled, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key")
		if err != nil || enabled {
			t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (false, nil)", enabled, err)
		}
		if *v0Hits != 0 {
			t.Fatalf("v0Hits = %d, want 0", *v0Hits)
		}
	})

	t.Run("over 1MiB config rejected", func(t *testing.T) {
		body := configForSize(int(maxResponseBytes) + 1024)
		server, v0Hits := serveConfig(t, body)
		if enabled, err := FetchExternalUsageStatistics(context.Background(), server.URL, "management-key"); !errors.Is(err, ErrProofUnavailable) || enabled {
			t.Fatalf("FetchExternalUsageStatistics() = (%v, %v), want (false, ErrProofUnavailable)", enabled, err)
		}
		if *v0Hits != 0 {
			t.Fatalf("v0Hits = %d, want 0", *v0Hits)
		}
	})
}
