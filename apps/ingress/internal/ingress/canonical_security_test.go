package ingress

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIngressCanonicalSecurityRejectsMultiEncodedAndMatrixSmuggling(t *testing.T) {
	var managerHits atomic.Int64
	var gatewayHits atomic.Int64

	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managerHits.Add(1)
		// Manager enforces canonical rejection on control/proxy paths.
		http.NotFound(w, r)
	}))
	t.Cleanup(manager.Close)

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(gateway.Close)

	managerURL, _ := url.Parse(manager.URL)
	gatewayURL, _ := url.Parse(gateway.URL)

	fresh := &FreshRoutes{}
	handler := NewFreshHandler(fresh, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
	handler.EnableFreshGatewayAdmission(func(context.Context) bool { return true })
	applyControlState(t, fresh, FreshRouteState{
		InstallationID:     "inst-sec-1",
		Generation:         "gen-sec-1",
		OperationID:        "op-sec-1",
		Revision:           1,
		Target:             "/cpamp-admin",
		InferenceTarget:    "/cpamp-api",
		SharedEntry:        false,
		Committed:          true,
		InferenceCommitted: true,
	}, http.StatusOK)

	deniedAtEdge := []struct {
		name   string
		method string
		target string
	}{
		{"triple_encoded_v8_management", http.MethodGet, "/v8%25252fmanagement/config/api-keys"},
		{"matrix_param_v8_management", http.MethodGet, "/v8;x=1/management/config/api-keys"},
		{"matrix_param_internal_fresh", http.MethodPost, "/internal;x=1/routing/fresh"},
		{"triple_encoded_internal_fresh", http.MethodPost, "/internal%25252frouting%25252ffresh"},
		{"matrix_param_retired_control", http.MethodGet, "/v0/management;x=1/auth-files"},
		{"triple_encoded_plugin_resource_escape", http.MethodGet, "/v0/resource/plugins/demo/%25252e%25252e/%25252e%25252e/v0/management/auth-files"},
		{"matrix_param_plugin_resource", http.MethodGet, "/v0;x=1/resource/plugins/demo/index.html"},
		{"plugin_resource_submodule_matrix", http.MethodGet, "/v0/resource/plugins/demo;x=1/index.html"},
		{"inference_triple_encoded_dot_escape", http.MethodGet, "/cpamp-api/v1/chat/%25252e%25252e/runtime"},
		{"inference_matrix_param_escape", http.MethodGet, "/cpamp-api/v1;x=1/models"},
		{"inference_control_byte", http.MethodGet, "/cpamp-api/v1/models%0afake"},
		// 10-layer nested encoding exceeds maxUnescapePasses and must fail closed.
		{"unconverged_10x_encoding", http.MethodGet, "/v1/models/%2525252525252525252e"},
		{"v8_management_encoded_query_delimiter", http.MethodGet, "/v8/management%3Ffoo=1"},
		{"v8_management_encoded_fragment_delimiter", http.MethodGet, "/v8/management%23frag"},
		{"internal_routing_fresh_encoded_query_delimiter", http.MethodGet, "/internal/routing/fresh%3Ffoo=1"},
		{"internal_drain_blocked_on_public_listener", http.MethodPost, "/internal/drain"},
		{"inference_runtime_encoded_query_delimiter", http.MethodGet, "/cpamp-api/v1/runtime%3Ffoo=1"},
		{"inference_runtime_encoded_fragment_delimiter", http.MethodGet, "/cpamp-api/v1/runtime%23frag"},
		{"inference_provider_v0_encoded_query_delimiter", http.MethodGet, "/cpamp-api/api/provider/v0%3Ffoo=1"},
		{"inference_provider_management_encoded_query_delimiter", http.MethodGet, "/cpamp-api/api/provider/management%3Ffoo=1"},
	}

	for _, tc := range deniedAtEdge {
		t.Run(tc.name, func(t *testing.T) {
			beforeMgr := managerHits.Load()
			beforeGw := gatewayHits.Load()
			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s status=%d, want 404", tc.method, tc.target, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("%s %s Cache-Control=%q, want no-store", tc.method, tc.target, cc)
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Fatalf("%s %s emitted Location=%q", tc.method, tc.target, loc)
			}
			if gatewayHits.Load() != beforeGw {
				t.Fatalf("%s %s reached model gateway!", tc.method, tc.target)
			}
			if managerHits.Load() != beforeMgr {
				t.Fatalf("%s %s reached manager instead of failing closed at Ingress edge!", tc.method, tc.target)
			}
		})
	}

	// Positive compatibility: single-encoded OpenAI/HF model ID on inference data plane still forwards cleanly.
	req := httptest.NewRequest(http.MethodGet, "/cpamp-api/v1/models/org%2Fgpt-4o", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gatewayHits.Load() != 1 {
		t.Fatalf("valid single-encoded inference model path failed: status=%d gatewayHits=%d", rec.Code, gatewayHits.Load())
	}

	// Raw wire fragment or RequestURI mismatch on inference prefix must fail closed with 404 no-store.
	fragReq := &http.Request{
		Method:     http.MethodGet,
		RequestURI: "/cpamp-api/v1/models#frag",
		URL:        &url.URL{Path: "/cpamp-api/v1/models#frag"},
		Header:     http.Header{},
	}
	fragRec := httptest.NewRecorder()
	handler.ServeHTTP(fragRec, fragReq)
	if fragRec.Code != http.StatusNotFound || fragRec.Header().Get("Cache-Control") != "no-store" || gatewayHits.Load() != 1 {
		t.Fatalf("fragment RequestURI mismatch status=%d cc=%q gatewayHits=%d, want 404 no-store 1",
			fragRec.Code, fragRec.Header().Get("Cache-Control"), gatewayHits.Load())
	}

	// RFC 7230 absolute-form positive parity for plugin resource classification and StripInferenceRequest.
	absPluginReq := &http.Request{
		Method:     http.MethodGet,
		RequestURI: "http://example.com/v0/resource/plugins/demo/index.html",
		URL:        &url.URL{Scheme: "http", Host: "example.com", Path: "/v0/resource/plugins/demo/index.html"},
		Header:     http.Header{},
	}
	if route := NewTransitionalClassifier().ClassifyRequest(absPluginReq); route != RouteManager {
		t.Fatalf("ClassifyRequest(RFC 7230 absolute-form plugin resource) = %v, want RouteManager", route)
	}
	absInfReq := &http.Request{
		Method:     http.MethodGet,
		RequestURI: "http://example.com/cpamp-api/v1/models",
		URL:        &url.URL{Scheme: "http", Host: "example.com", Path: "/cpamp-api/v1/models"},
		Header:     http.Header{},
	}
	if stripped, ok := StripInferenceRequest(absInfReq, "/cpamp-api"); !ok || stripped.URL.Path != "/v1/models" {
		t.Fatalf("StripInferenceRequest(RFC 7230 absolute-form) ok=%v stripped=%v", ok, stripped)
	}

	// SharedEntry mode must not route matrix-parameter inference paths (/app/v1;x=1/models) to Manager;
	// it must reject them locally with 404 no-store and 0 Manager/Gateway hits.
	sharedFresh := &FreshRoutes{}
	sharedHandler := NewFreshHandler(sharedFresh, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
	sharedHandler.EnableFreshGatewayAdmission(func(context.Context) bool { return true })
	applyControlState(t, sharedFresh, FreshRouteState{
		InstallationID:     "inst-shared-sec",
		Generation:         "gen-shared-sec",
		OperationID:        "op-shared-sec",
		Revision:           2,
		Target:             "/app",
		InferenceTarget:    "/app",
		SharedEntry:        true,
		Committed:          true,
		InferenceCommitted: true,
	}, http.StatusOK)

	beforeSharedMgr := managerHits.Load()
	beforeSharedGw := gatewayHits.Load()
	sharedMatrixReq := httptest.NewRequest(http.MethodGet, "/app/v1;x=1/models", nil)
	sharedMatrixRec := httptest.NewRecorder()
	sharedHandler.ServeHTTP(sharedMatrixRec, sharedMatrixReq)
	if sharedMatrixRec.Code != http.StatusNotFound || sharedMatrixRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("SharedEntry /app/v1;x=1/models status=%d cc=%q, want 404 no-store",
			sharedMatrixRec.Code, sharedMatrixRec.Header().Get("Cache-Control"))
	}
	if managerHits.Load() != beforeSharedMgr || gatewayHits.Load() != beforeSharedGw {
		t.Fatalf("SharedEntry /app/v1;x=1/models leaked upstream: mgr %d->%d gw %d->%d",
			beforeSharedMgr, managerHits.Load(), beforeSharedGw, gatewayHits.Load())
	}

	// Semicolon-containing committed controlBasePaths (including reserved-name-adjacent
	// "/models;blue", "/v0;blue/resource/plugins", and "/console;blue" after retiring
	// "/console") must classify as RouteManager in both Classify and ClassifyRequest
	// without matrix-stripping false-denies, while genuine and smuggled plugin-resource
	// probes remain strictly enforced.
	for _, semiPrefix := range []string{"/models;blue", "/v0;blue/resource/plugins"} {
		semiFresh := &FreshRoutes{}
		applyControlState(t, semiFresh, FreshRouteState{
			InstallationID: "inst-semi-" + semiPrefix,
			Generation:     "gen-semi-" + semiPrefix,
			OperationID:    "op-semi-" + semiPrefix,
			Revision:       1,
			Target:         semiPrefix,
			Committed:      true,
		}, http.StatusOK)
		semiClassifier := NewClassifier(semiFresh)
		for _, target := range []string{semiPrefix, semiPrefix + "/overview", semiPrefix + "/api/v2/operation"} {
			if got := semiClassifier.Classify(target); got != RouteManager {
				t.Fatalf("Classify(%s) with active %s = %v, want RouteManager", target, semiPrefix, got)
			}
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				req := httptest.NewRequest(method, target, nil)
				if got := semiClassifier.ClassifyRequest(req); got != RouteManager {
					t.Fatalf("ClassifyRequest(%s %s) with active %s = %v, want RouteManager", method, target, semiPrefix, got)
				}
			}
		}
		if got := semiClassifier.Classify("/v0/resource/plugins/demo"); got != RouteDeny {
			t.Fatalf("Classify(/v0/resource/plugins/demo) with active %s = %v, want RouteDeny", semiPrefix, got)
		}
		if got := semiClassifier.ClassifyRequest(httptest.NewRequest(http.MethodGet, "/v0/resource/plugins/demo", nil)); got != RouteManager {
			t.Fatalf("ClassifyRequest(GET /v0/resource/plugins/demo) with active %s = %v, want RouteManager", semiPrefix, got)
		}
		if got := semiClassifier.ClassifyRequest(httptest.NewRequest(http.MethodPost, "/v0/resource/plugins/demo", nil)); got != RouteDeny {
			t.Fatalf("ClassifyRequest(POST /v0/resource/plugins/demo) with active %s = %v, want RouteDeny", semiPrefix, got)
		}
		if got := semiClassifier.ClassifyRequest(httptest.NewRequest(http.MethodGet, "/v0;other/resource/plugins/demo", nil)); got != RouteDeny {
			t.Fatalf("ClassifyRequest(GET /v0;other/resource/plugins/demo) with active %s = %v, want RouteDeny", semiPrefix, got)
		}
	}

	rotatedClassifier := NewOwnershipClassifier(
		ControlMatcherFunc(func(p string) bool {
			return p == "/console;blue" || len(p) > len("/console;blue") && p[:len("/console;blue")+1] == "/console;blue/"
		}),
		ControlMatcherFunc(func(p string) bool {
			return p == "/console" || len(p) > len("/console") && p[:len("/console")+1] == "/console/"
		}),
	)
	if got := rotatedClassifier.ClassifyRequest(httptest.NewRequest(http.MethodGet, "/console;blue/api/v2/operation", nil)); got != RouteManager {
		t.Fatalf("ClassifyRequest(/console;blue/api/v2/operation) after retiring /console = %v, want RouteManager", got)
	}
	if got := rotatedClassifier.ClassifyRequest(httptest.NewRequest(http.MethodGet, "/console/api/v2/operation", nil)); got != RouteDeny {
		t.Fatalf("ClassifyRequest(/console/api/v2/operation) on retired /console = %v, want RouteDeny", got)
	}
	if got := rotatedClassifier.ClassifyRequest(httptest.NewRequest(http.MethodGet, "/console;other/api/v2/operation", nil)); got != RouteDeny {
		t.Fatalf("ClassifyRequest(/console;other/api/v2/operation) against retired /console = %v, want RouteDeny", got)
	}
}

func TestIngressManagerLegEnforcesProtocolHardeningWhileGatewayAllowsWebSocket(t *testing.T) {
	var observedUpgrade atomic.Value
	var observedConnection atomic.Value
	var observedTe atomic.Value
	var observedTrailer atomic.Value
	var observedExpect atomic.Value

	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observedUpgrade.Store(r.Header.Get("Upgrade"))
		observedConnection.Store(r.Header.Get("Connection"))
		observedTe.Store(r.Header.Get("Te"))
		observedTrailer.Store(r.Header.Get("Trailer"))
		observedExpect.Store(r.Header.Get("Expect"))

		switch r.URL.Path {
		case "/cpamp-admin/unsolicited-101", "/v0/resource/plugins/demo/unsolicited-101":
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = buf.Flush()
		case "/cpamp-admin/early-hints":
			w.Header().Add("Link", "</early.js>; rel=preload")
			w.Header().Set("X-Early-Hint", "must-not-leak")
			w.Header().Set("X-Robots-Tag", "index, follow")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del("Link")
			w.Header().Del("X-Early-Hint")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Robots-Tag", "index, follow")
			w.Header().Add("Vary", "Accept-Encoding")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v0/resource/plugins/demo/trailers":
			w.Header().Set("Trailer", "Set-Cookie, X-Plugin-Trailer")
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<h1>demo</h1>"))
			w.Header().Set("Set-Cookie", "planted=1; Path=/")
			w.Header().Set("X-Plugin-Trailer", "drop-me")
			w.Header().Set(http.TrailerPrefix+"X-Unannounced", "drop-me-too")
		case "/cpamp-admin/v0/management/config.yaml":
			enc := r.Header.Values("Content-Encoding")
			if len(enc) > 0 && !strings.EqualFold(strings.TrimSpace(strings.Join(enc, ",")), "identity") {
				http.Error(w, "unsupported Content-Encoding", http.StatusUnsupportedMediaType)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-CPAMP-Route-Owner", "gateway-spoofed")
			w.Header().Set("X-Robots-Tag", "index, follow")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	t.Cleanup(manager.Close)

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Connection"), "upgrade") && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nX-Robots-Tag: index, follow\r\n\r\n")
			_ = buf.Flush()
			line, err := buf.ReadString('\n')
			if err == nil {
				_, _ = buf.WriteString("echo:" + line)
				_ = buf.Flush()
			}
			return
		}
		w.Header().Set("X-CPAMP-Route-Owner", "manager-spoofed")
		w.Header().Set("X-Robots-Tag", "index, follow")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(gateway.Close)

	managerURL, _ := url.Parse(manager.URL)
	gatewayURL, _ := url.Parse(gateway.URL)
	fresh := &FreshRoutes{}
	handler := NewFreshHandler(fresh, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
	handler.EnableFreshGatewayAdmission(func(context.Context) bool { return true })
	applyControlState(t, fresh, FreshRouteState{
		InstallationID:     "inst-proto-1",
		Generation:         "gen-proto-1",
		OperationID:        "op-proto-1",
		Revision:           1,
		Target:             "/cpamp-admin",
		InferenceTarget:    "/cpamp-api",
		SharedEntry:        false,
		Committed:          true,
		InferenceCommitted: true,
	}, http.StatusOK)

	ingressSrv := httptest.NewServer(handler)
	t.Cleanup(ingressSrv.Close)

	t.Run("manager_strips_upgrade_and_hop_headers_outbound", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, ingressSrv.URL+"/cpamp-admin/api/v2/operation", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Te", "trailers")
		req.Header.Set("Trailer", "X-Client-Trailer")
		req.Header.Set("Expect", "100-continue")
		resp, err := ingressSrv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
		if got := observedUpgrade.Load().(string); got != "" {
			t.Fatalf("manager upstream received Upgrade=%q", got)
		}
		if got := observedConnection.Load().(string); got != "" {
			t.Fatalf("manager upstream received Connection=%q", got)
		}
		if got := observedTe.Load().(string); got != "" {
			t.Fatalf("manager upstream received Te=%q", got)
		}
		if got := observedTrailer.Load().(string); got != "" {
			t.Fatalf("manager upstream received Trailer=%q", got)
		}
		if got := observedExpect.Load().(string); got != "" {
			t.Fatalf("manager upstream received Expect=%q", got)
		}
	})

	t.Run("manager_rejects_unsolicited_101_with_502", func(t *testing.T) {
		for _, target := range []string{"/cpamp-admin/unsolicited-101", "/v0/resource/plugins/demo/unsolicited-101"} {
			resp, err := ingressSrv.Client().Get(ingressSrv.URL + target)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("GET %s status=%d, want 502", target, resp.StatusCode)
			}
		}
	})

	t.Run("manager_drops_103_early_hints_preserving_route_owner_header", func(t *testing.T) {
		var got1xx atomic.Int32
		trace := &httptrace.ClientTrace{
			Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
				got1xx.Add(1)
				return nil
			},
		}
		req, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace),
			http.MethodGet, ingressSrv.URL+"/cpamp-admin/early-hints", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := ingressSrv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
			t.Fatalf("status=%d body=%q, want 200 ok", resp.StatusCode, string(body))
		}
		if got1xx.Load() != 0 {
			t.Fatalf("received %d 1xx responses, want 0", got1xx.Load())
		}
		if owner := resp.Header.Get("X-CPAMP-Route-Owner"); owner != "manager" {
			t.Fatalf("X-CPAMP-Route-Owner=%q, want manager", owner)
		}
		if got := resp.Header.Values(robotsTagHeader); len(got) != 1 || got[0] != noIndexRobotsTag {
			t.Fatalf("X-Robots-Tag = %v, want [%q]", got, noIndexRobotsTag)
		}
		if link := resp.Header.Get("Link"); link != "" {
			t.Fatalf("103 Link header leaked: %q", link)
		}
		if hint := resp.Header.Get("X-Early-Hint"); hint != "" {
			t.Fatalf("103 X-Early-Hint header leaked: %q", hint)
		}
	})

	t.Run("manager_clears_announced_and_unannounced_response_trailers", func(t *testing.T) {
		resp, err := ingressSrv.Client().Get(ingressSrv.URL + "/v0/resource/plugins/demo/trailers")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
		if len(resp.Trailer) != 0 {
			t.Fatalf("manager response trailers survived: %#v", resp.Trailer)
		}
		if tr := resp.Header.Get("Trailer"); tr != "" {
			t.Fatalf("manager Trailer header survived: %q", tr)
		}
		if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 {
			t.Fatalf("trailer Set-Cookie survived in headers: %v", cookies)
		}
	})

	t.Run("manager_strips_upstream_route_owner_spoofing", func(t *testing.T) {
		resp, err := ingressSrv.Client().Get(ingressSrv.URL + "/cpamp-admin/healthz")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if got := resp.Header.Values("X-CPAMP-Route-Owner"); len(got) != 1 || got[0] != "manager" {
			t.Fatalf("X-CPAMP-Route-Owner = %v, want [manager]", got)
		}
		if got := resp.Header.Values(robotsTagHeader); len(got) != 1 || got[0] != noIndexRobotsTag {
			t.Fatalf("X-Robots-Tag = %v, want [%q]", got, noIndexRobotsTag)
		}
	})

	t.Run("gateway_strips_upstream_route_owner_spoofing", func(t *testing.T) {
		resp, err := ingressSrv.Client().Get(ingressSrv.URL + "/cpamp-api/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%d, want 200", resp.StatusCode)
		}
		if got := resp.Header.Values("X-CPAMP-Route-Owner"); len(got) != 1 || got[0] != "gateway" {
			t.Fatalf("X-CPAMP-Route-Owner = %v, want [gateway]", got)
		}
		if got := resp.Header.Values(robotsTagHeader); len(got) != 1 || got[0] != noIndexRobotsTag {
			t.Fatalf("X-Robots-Tag = %v, want [%q]", got, noIndexRobotsTag)
		}
	})

	t.Run("manager_preserves_content_encoding_across_connection_nomination_for_415", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			connection string
			encoding   string
			wantStatus int
		}{
			{"direct_gzip", "", "gzip", http.StatusUnsupportedMediaType},
			{"connection_nominated_gzip", "Content-Encoding", "gzip", http.StatusUnsupportedMediaType},
			{"connection_nominated_without_header", "keep-alive, Content-Encoding", "", http.StatusUnsupportedMediaType},
			{"connection_nominated_identity", "Content-Encoding", "identity", http.StatusUnsupportedMediaType},
			{"identity_allowed", "", "identity", http.StatusOK},
		} {
			req, err := http.NewRequest(http.MethodPut, ingressSrv.URL+"/cpamp-admin/v0/management/config.yaml", strings.NewReader("port: 8317\n"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.connection != "" {
				req.Header.Set("Connection", tc.connection)
			}
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			resp, err := ingressSrv.Client().Do(req)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("%s status=%d, want %d", tc.name, resp.StatusCode, tc.wantStatus)
			}
			if got := resp.Header.Values(robotsTagHeader); len(got) != 1 || got[0] != noIndexRobotsTag {
				t.Fatalf("%s X-Robots-Tag=%v, want [%q]", tc.name, got, noIndexRobotsTag)
			}
		}
	})

	t.Run("gateway_websocket_101_upgrade_still_succeeds", func(t *testing.T) {
		ingressAddr := strings.TrimPrefix(ingressSrv.URL, "http://")
		conn, err := net.DialTimeout("tcp", ingressAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial ingress: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, err = io.WriteString(conn, "GET /cpamp-api/v1/responses HTTP/1.1\r\nHost: public.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		if err != nil {
			t.Fatalf("write upgrade request: %v", err)
		}
		reader := bufio.NewReader(conn)
		statusLine, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
			t.Fatalf("gateway upgrade status=%q err=%v, want 101 Switching Protocols", statusLine, err)
		}
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read upgrade headers: %v", err)
			}
			if strings.HasPrefix(strings.ToLower(line), "x-robots-tag:") {
				t.Fatalf("101 upgrade unexpectedly carried X-Robots-Tag header: %q", line)
			}
			if line == "\r\n" {
				break
			}
		}
		if _, err := io.WriteString(conn, "ping\n"); err != nil {
			t.Fatalf("write upgraded frame: %v", err)
		}
		reply, err := reader.ReadString('\n')
		if err != nil || reply != "echo:ping\n" {
			t.Fatalf("upgraded echo reply=%q err=%v, want echo:ping", reply, err)
		}
	})
}

func TestIngressDeniesMixedCasePrivateManagementPathsInAllModes(t *testing.T) {
	managerURL, _ := url.Parse("http://127.0.0.1:1")
	gatewayURL, _ := url.Parse("http://127.0.0.1:2")
	fresh := &FreshRoutes{}
	legacyHandler := NewFreshHandler(fresh, managerURL, gatewayURL, log.New(io.Discard, "", 0), nil)
	legacyHandler.EnablePreFreshPosture(func(context.Context) PreFreshPosture { return PreFreshLegacyGateway })

	paths := []string{
		"/V8/management/config",
		"/Internal/v1/trial",
		"/V8/management/%2e/config",
		"/INTERNAL/V1/TRIAL",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			// A classifier-level check: the case-insensitive boundary predicate
			// must classify the path as denied in every posture mode.
			if !privateRoutingCandidate([]string{path}) {
				t.Fatalf("privateRoutingCandidate(%q) = false, want true", path)
			}
			// The classifier must return RouteDeny in every posture, including the
			// legacy gateway posture that bypasses some Fresh routes.
			req := httptest.NewRequest(http.MethodGet, "http://cpamp.example"+path, nil)
			if got := legacyHandler.classifier.ClassifyRequest(req); got != RouteDeny {
				t.Fatalf("ClassifyRequest(%q) = %v, want RouteDeny", path, got)
			}
			// RouteDeny answers 404 no-store and never forwards upstream.
			rec := httptest.NewRecorder()
			legacyHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("legacy route %s status = %d, want 404", path, rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("legacy route %s Cache-Control = %q, want no-store", path, cc)
			}
		})
	}
}
