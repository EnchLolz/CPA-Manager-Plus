package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

func TestProxyPluginStoreProjectionV8AndV0(t *testing.T) {
	adaptedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schema_version": 1,
			"plugins": [
				{
					"id": "workbuddy",
					"repository": "https://github.com/router-for-me/workbuddy",
					"tier": "native",
					"capabilities": ["manifest-v1", "host-bridge-v1"],
					"verified_version": "1.2.0",
					"min_cpamp_version": "2.0.0-rc.1",
					"min_cpa_version": "8.1.29",
					"verified_at": "2026-12-21"
				}
			]
		}`))
	}))
	defer adaptedServer.Close()

	storePayload := `{
		"sources": [
			{"id": "cpamp", "name": "raw.githubusercontent.com", "url": "` + pluginstore.CPAMPStoreSourceURL + `"},
			{"id": "official", "name": "Official Store", "url": "https://raw.githubusercontent.com/router-for-me/plugins/main/registry.json"}
		],
		"source_errors": [
			{"source_url": "` + pluginstore.CPAMPStoreOfficialSubSourceURL + `", "source_name": "raw.githubusercontent.com", "error": "timeout"}
		],
		"plugins": [
			{
				"id": "cpamp-tool",
				"source_url": "` + pluginstore.CPAMPStoreSourceURL + `",
				"source_name": "raw.githubusercontent.com",
				"repository": "https://github.com/cpamp-hq/cpamp-tool"
			},
			{
				"id": "workbuddy",
				"source_url": "https://raw.githubusercontent.com/router-for-me/plugins/main/registry.json",
				"source_name": "Official Store",
				"repository": "https://github.com/router-for-me/workbuddy"
			}
		]
	}`

	var observedAcceptEncoding atomic.Value
	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		observedAcceptEncoding.Store(r.Header.Get("Accept-Encoding"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(storePayload))
	})

	svc := fixture.service
	svc.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
		URL: adaptedServer.URL,
	}))
	var beforeHookCalls atomic.Int32
	svc.SetBeforePluginStoreRead(func(context.Context) {
		beforeHookCalls.Add(1)
	})

	for _, tc := range []struct {
		name string
		path string
		call func(w http.ResponseWriter, r *http.Request)
	}{
		{
			name: "v8",
			path: "/v8/management/plugins/store",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyV8Management(w, r, func(rw http.ResponseWriter, status int, err error) {
					http.Error(rw, err.Error(), status)
				}, func(rw http.ResponseWriter) {
					rw.WriteHeader(http.StatusMethodNotAllowed)
				})
			},
		},
		{
			name: "v0",
			path: "/v0/management/plugin-store",
			call: func(w http.ResponseWriter, r *http.Request) {
				svc.ProxyManagement(w, r, func(rw http.ResponseWriter, status int, err error) {
					http.Error(rw, err.Error(), status)
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := beforeHookCalls.Load()
			req := httptest.NewRequest(http.MethodGet, "http://example.test"+tc.path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			req.Header.Set("Connection", "Accept-Encoding")
			rr := httptest.NewRecorder()

			tc.call(rr, req)

			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
			}
			if beforeHookCalls.Load() != before+1 {
				t.Fatalf("beforePluginStoreRead was not invoked")
			}
			if gotEnc, _ := observedAcceptEncoding.Load().(string); gotEnc != "identity" {
				t.Fatalf("upstream Accept-Encoding = %q, want identity", gotEnc)
			}

			var doc map[string]any
			if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
				t.Fatalf("decode projected body: %v", err)
			}
			sources := doc["sources"].([]any)
			s0 := sources[0].(map[string]any)
			if s0["is_cpamp"] != true || s0["name"] != pluginstore.CPAMPStoreSourceDisplayName {
				t.Fatalf("unexpected projected source: %+v", s0)
			}
			errs := doc["source_errors"].([]any)
			e0 := errs[0].(map[string]any)
			if e0["is_cpamp"] != true || e0["source_name"] != pluginstore.CPAMPStoreSourceDisplayName {
				t.Fatalf("unexpected projected source_error: %+v", e0)
			}
			plugins := doc["plugins"].([]any)
			p0 := plugins[0].(map[string]any)
			if p0["is_cpamp"] != true || p0["is_cpamp_repository"] != true || p0["source_name"] != pluginstore.CPAMPStoreSourceDisplayName {
				t.Fatalf("unexpected projected cpamp plugin: %+v", p0)
			}
			p1 := plugins[1].(map[string]any)
			adapt, ok := p1["cpamp_adaptation"].(map[string]any)
			if !ok || adapt["tier"] != "native" || adapt["verified_version"] != "1.2.0" {
				t.Fatalf("expected cross-source cpamp_adaptation on workbuddy: %+v", p1)
			}
		})
	}
}

func TestProxyPluginStoreGracefulFallbackWhenAdaptedIndexFails(t *testing.T) {
	failingAdapted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer failingAdapted.Close()

	fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"sources": [{"id": "cpamp", "name": "raw.githubusercontent.com", "url": "` + pluginstore.CPAMPStoreSourceURL + `"}],
			"plugins": [{"id": "cpamp-tool", "source_url": "` + pluginstore.CPAMPStoreSourceURL + `", "source_name": "raw.githubusercontent.com", "repository": "https://github.com/cpamp-hq/cpamp-tool"}]
		}`))
	})
	svc := fixture.service
	svc.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
		URL: failingAdapted.URL,
	}))

	req := httptest.NewRequest(http.MethodGet, "http://example.test/v8/management/plugins/store", nil)
	rr := httptest.NewRecorder()
	svc.ProxyV8Management(rr, req, func(rw http.ResponseWriter, status int, err error) {
		http.Error(rw, err.Error(), status)
	}, func(rw http.ResponseWriter) {
		rw.WriteHeader(http.StatusMethodNotAllowed)
	})

	if rr.Code != http.StatusOK {
		t.Fatalf("store read failed on adapted.json outage: status=%d body=%s", rr.Code, rr.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	p0 := doc["plugins"].([]any)[0].(map[string]any)
	if p0["is_cpamp"] != true || p0["is_cpamp_repository"] != true || p0["source_name"] != pluginstore.CPAMPStoreSourceDisplayName {
		t.Fatalf("expected CPAMP projection to still succeed during adapted.json outage: %+v", p0)
	}
	if _, exists := p0["cpamp_adaptation"]; exists {
		t.Fatalf("unexpected cpamp_adaptation during outage: %+v", p0["cpamp_adaptation"])
	}
}

func TestProxyPluginStoreResponseEncodingAndSizeGuards(t *testing.T) {
	adaptedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"schema_version": 1,
			"plugins": [{
				"id": "workbuddy",
				"repository": "https://github.com/router-for-me/workbuddy",
				"tier": "native",
				"capabilities": ["manifest-v1", "host-bridge-v1"],
				"verified_version": "1.2.0"
			}]
		}`))
	}))
	defer adaptedServer.Close()

	storeJSON := `{
		"sources": [
			{"id": "cpamp", "name": "raw.githubusercontent.com", "url": "` + pluginstore.CPAMPStoreSourceURL + `"}
		],
		"plugins": [
			{
				"id": "workbuddy",
				"source_url": "https://raw.githubusercontent.com/router-for-me/plugins/main/registry.json",
				"source_name": "Official Store",
				"repository": "https://github.com/router-for-me/workbuddy"
			},
			{
				"id": "untrusted-plugin",
				"source_url": "` + pluginstore.CPAMPStoreSourceURL + `",
				"source_name": "raw.githubusercontent.com",
				"repository": "https://github.com/someone/untrusted-plugin",
				"cpamp_adaptation": {"tier": "native", "capabilities": ["manifest-v1"]}
			}
		]
	}`

	gzipBytes := func(t *testing.T, data []byte) []byte {
		t.Helper()
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(data); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		return buf.Bytes()
	}

	callV8Store := func(svc *Service) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://example.test/v8/management/plugins/store", nil)
		rr := httptest.NewRecorder()
		svc.ProxyV8Management(rr, req, func(rw http.ResponseWriter, status int, err error) {
			http.Error(rw, err.Error(), status)
		}, func(rw http.ResponseWriter) {
			rw.WriteHeader(http.StatusMethodNotAllowed)
		})
		return rr
	}

	t.Run("bounded gzip upstream response is decoded, Content-Encoding stripped, and projected", func(t *testing.T) {
		compressed := gzipBytes(t, []byte(storeJSON))
		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "GZIP")
			_, _ = w.Write(compressed)
		})
		fixture.service.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
			URL: adaptedServer.URL,
		}))

		rr := callV8Store(fixture.service)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s, want 200", rr.Code, rr.Body.String())
		}
		if ce := rr.Header().Get("Content-Encoding"); ce != "" {
			t.Fatalf("Content-Encoding = %q, want stripped", ce)
		}

		var doc map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
			t.Fatalf("decode projected gzip body: %v", err)
		}
		sources := doc["sources"].([]any)
		s0 := sources[0].(map[string]any)
		if s0["is_cpamp"] != true || s0["name"] != pluginstore.CPAMPStoreSourceDisplayName {
			t.Fatalf("unexpected projected source: %+v", s0)
		}
		plugins := doc["plugins"].([]any)
		p0 := plugins[0].(map[string]any)
		if adapt, ok := p0["cpamp_adaptation"].(map[string]any); !ok || adapt["tier"] != "native" || adapt["verified_version"] != "1.2.0" {
			t.Fatalf("expected verified cpamp_adaptation on workbuddy: %+v", p0)
		}
		p1 := plugins[1].(map[string]any)
		if _, exists := p1["cpamp_adaptation"]; exists {
			t.Fatalf("untrusted cpamp_adaptation was not stripped after gzip decode: %+v", p1)
		}
		if p1["is_cpamp"] != true || p1["is_cpamp_repository"] != false {
			t.Fatalf("unexpected projected untrusted plugin: %+v", p1)
		}
	})

	t.Run("unsupported Content-Encoding fails closed without leaking body", func(t *testing.T) {
		for _, encoding := range []string{"br", "deflate", "gzip, gzip", ""} {
			t.Run("encoding="+encoding, func(t *testing.T) {
				fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header()["Content-Encoding"] = []string{encoding}
					_, _ = w.Write([]byte(storeJSON))
				})
				fixture.service.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
					URL: adaptedServer.URL,
				}))

				rr := callV8Store(fixture.service)
				if rr.Code != http.StatusBadGateway {
					t.Fatalf("Content-Encoding %q status = %d body=%q, want 502", encoding, rr.Code, rr.Body.String())
				}
				if strings.Contains(rr.Body.String(), "cpamp_adaptation") {
					t.Fatalf("unsupported Content-Encoding %q leaked unprojected cpamp_adaptation", encoding)
				}
			})
		}
	})

	t.Run("oversized plain response fails closed without leaking cpamp_adaptation", func(t *testing.T) {
		padding := strings.Repeat("a", maxPluginStoreResponseBytes+1024)
		oversized := `{"plugins":[{"id":"oversized","source_url":"https://custom.example/reg.json","cpamp_adaptation":{"tier":"native","capabilities":["manifest-v1"]},"pad":"` + padding + `"}]}`

		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(oversized))
		})
		fixture.service.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
			URL: adaptedServer.URL,
		}))

		rr := callV8Store(fixture.service)
		if rr.Code != http.StatusBadGateway {
			t.Fatalf("oversized plain status = %d, want 502", rr.Code)
		}
		if strings.Contains(rr.Body.String(), "cpamp_adaptation") {
			t.Fatal("oversized plain response leaked unprojected cpamp_adaptation")
		}
	})

	t.Run("oversized gzip decompressed response fails closed without leaking cpamp_adaptation", func(t *testing.T) {
		padding := strings.Repeat("b", maxPluginStoreResponseBytes+1024)
		oversized := `{"plugins":[{"id":"oversized-gz","source_url":"https://custom.example/reg.json","cpamp_adaptation":{"tier":"native","capabilities":["manifest-v1"]},"pad":"` + padding + `"}]}`
		compressed := gzipBytes(t, []byte(oversized))
		if int64(len(compressed)) >= maxPluginStoreResponseBytes {
			t.Fatalf("expected compressed test body to stay well under limit, got %d bytes", len(compressed))
		}

		fixture := newPluginProxyFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(compressed)
		})
		fixture.service.SetAdaptedCache(pluginstore.NewAdaptedCacheWithOptions(pluginstore.AdaptedCacheOptions{
			URL: adaptedServer.URL,
		}))

		rr := callV8Store(fixture.service)
		if rr.Code != http.StatusBadGateway {
			t.Fatalf("oversized gzip status = %d, want 502", rr.Code)
		}
		if strings.Contains(rr.Body.String(), "cpamp_adaptation") {
			t.Fatal("oversized gzip response leaked unprojected cpamp_adaptation")
		}
	})
}
