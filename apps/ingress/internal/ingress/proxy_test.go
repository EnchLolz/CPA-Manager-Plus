package ingress

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestHandlerPreservesStreamingResponse(t *testing.T) {
	firstFlushed := make(chan struct{})
	releaseSecond := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		close(firstFlushed)
		<-releaseSecond
		_, _ = io.WriteString(w, "data: second\n\n")
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	response, err := proxy.Client().Get(proxy.URL + "/v1/responses")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	select {
	case <-firstFlushed:
	case <-time.After(time.Second):
		t.Fatal("upstream did not flush first event")
	}
	first, err := bufio.NewReader(response.Body).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if first != "data: first\n" {
		t.Fatalf("first streamed line = %q", first)
	}
	close(releaseSecond)
}

func TestHandlerStreamsRequestBodyWithoutFullBuffering(t *testing.T) {
	readFirst := make(chan struct{})
	releaseRead := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := make([]byte, 5)
		if _, err := io.ReadFull(r.Body, first); err != nil {
			t.Errorf("read first request chunk: %v", err)
			return
		}
		if string(first) != "first" {
			t.Errorf("first request chunk = %q", first)
			return
		}
		close(readFirst)
		<-releaseRead
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read remaining request: %v", err)
			return
		}
		if string(body) != "second" {
			t.Errorf("remaining request body = %q", body)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	reader, writer := io.Pipe()
	request, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/chat/completions", reader)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		response, err := proxy.Client().Do(request)
		if response != nil {
			_ = response.Body.Close()
		}
		result <- err
	}()
	if _, err := io.WriteString(writer, "first"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-readFirst:
	case <-time.After(time.Second):
		t.Fatal("proxy buffered the full request before forwarding")
	}
	close(releaseRead)
	if _, err := io.WriteString(writer, "second"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestHandlerProxiesWebSocketUpgrade(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Connection"), "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "upgrade required", http.StatusBadRequest)
			return
		}
		connection, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer connection.Close()
		_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = buffered.Flush()
		message := make([]byte, 4)
		if _, err := io.ReadFull(buffered, message); err != nil {
			t.Errorf("read upgraded payload: %v", err)
			return
		}
		_, _ = connection.Write(message)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	address := strings.TrimPrefix(proxy.URL, "http://")
	connection, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(connection, "GET /v1/websocket HTTP/1.1\r\nHost: public.example:18317\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(connection)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "101 Switching Protocols") {
		t.Fatalf("upgrade status = %q", status)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := connection.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 4)
	if _, err := io.ReadFull(reader, message); err != nil {
		t.Fatal(err)
	}
	if string(message) != "ping" {
		t.Fatalf("upgraded payload = %q", message)
	}
}

func TestHandlerPropagatesClientCancellation(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, proxy.URL+"/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		response, err := proxy.Client().Do(request)
		if response != nil {
			_ = response.Body.Close()
		}
		result <- err
	}()
	<-started
	cancel()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("upstream context was not cancelled")
	}
	if err := <-result; err == nil {
		t.Fatal("cancelled client request unexpectedly succeeded")
	}
}

func TestHandlerRebuildsForwardingHeadersAndPreservesRequest(t *testing.T) {
	type observation struct {
		host, authorization, userAgent, body string
		forwarded, forwardedFor              string
		forwardedHost, forwardedProto        string
		realIP                               string
	}
	observed := make(chan observation, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		observed <- observation{
			host: r.Host, authorization: r.Header.Get("Authorization"), userAgent: r.UserAgent(), body: string(body),
			forwarded: r.Header.Get("Forwarded"), forwardedFor: r.Header.Get("X-Forwarded-For"),
			forwardedHost: r.Header.Get("X-Forwarded-Host"), forwardedProto: r.Header.Get("X-Forwarded-Proto"),
			realIP: r.Header.Get("X-Real-IP"),
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	request, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "public.example:18317"
	request.Header.Set("Authorization", "Bearer provider-secret")
	request.Header.Set("User-Agent", "cpamp-client/1")
	request.Header.Set("Forwarded", "for=spoofed;proto=https")
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	request.Header.Set("X-Forwarded-Host", "spoofed.example")
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Real-IP", "203.0.113.10")
	response, err := proxy.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	got := <-observed
	if got.host != "public.example:18317" || got.authorization != "Bearer provider-secret" || got.userAgent != "cpamp-client/1" || got.body != "payload" {
		t.Fatalf("request semantics changed: %+v", got)
	}
	if got.forwarded != "" || got.realIP != "" || strings.Contains(got.forwardedFor, "203.0.113.9") {
		t.Fatalf("spoofed forwarding metadata survived: %+v", got)
	}
	if net.ParseIP(strings.TrimSpace(got.forwardedFor)) == nil {
		t.Fatalf("rebuilt X-Forwarded-For = %q", got.forwardedFor)
	}
	if got.forwardedHost != "public.example:18317" || got.forwardedProto != "http" {
		t.Fatalf("rebuilt forwarding metadata = %+v", got)
	}
}

func TestHandlerClassifiesDecodedControlPath(t *testing.T) {
	managerHit := make(chan string, 1)
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managerHit <- r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "encoded control path reached Gateway", http.StatusBadGateway)
	}))
	defer gateway.Close()
	managerTarget, err := url.Parse(manager.URL)
	if err != nil {
		t.Fatal(err)
	}
	gatewayTarget, err := url.Parse(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(NewHandler(
		NewTransitionalClassifier(),
		managerTarget,
		gatewayTarget,
		log.New(io.Discard, "", 0),
	))
	defer proxy.Close()

	response, err := proxy.Client().Get(proxy.URL + "/%76%30/management/config")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("encoded control path status = %d", response.StatusCode)
	}
	if got := <-managerHit; got != "/v0/management/config" {
		t.Fatalf("decoded Manager path = %q", got)
	}
}

func TestHandlerRetiredAndAmbiguousControlNeverFallThroughToGateway(t *testing.T) {
	managerRequests := make(chan *http.Request, 16)
	gatewayRequests := make(chan *http.Request, 16)
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managerRequests <- r
		if strings.HasPrefix(r.URL.Path, FixedBootstrapDiscoveryPath) {
			if r.URL.Path != FixedBootstrapDiscoveryPath {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayRequests <- r
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	managerTarget, err := url.Parse(manager.URL)
	if err != nil {
		t.Fatal(err)
	}
	gatewayTarget, err := url.Parse(gateway.URL)
	if err != nil {
		t.Fatal(err)
	}
	classifier := NewOwnershipClassifier(
		ControlMatcherFunc(func(value string) bool { return value == "/control" || strings.HasPrefix(value, "/control/") }),
		ControlMatcherFunc(func(value string) bool { return value == "/retired" || strings.HasPrefix(value, "/retired/") }),
	)
	proxy := httptest.NewServer(NewHandler(classifier, managerTarget, gatewayTarget, log.New(io.Discard, "", 0)))
	defer proxy.Close()

	for _, test := range []struct {
		target string
		want   int
	}{
		{target: "/retired/control", want: http.StatusNotFound},
		{target: "/retired%2fcontrol", want: http.StatusNotFound},
		{target: "/control/%252e%252e/control", want: http.StatusNoContent},
		{target: FixedBootstrapDiscoveryPath, want: http.StatusMethodNotAllowed},
		{target: FixedBootstrapDiscoveryPath + "/", want: http.StatusNotFound},
	} {
		req, err := http.NewRequest(http.MethodPost, proxy.URL+test.target, strings.NewReader("payload"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer manager-secret")
		req.Header.Set("X-CPA-Management-Key", "cpa-looking-secret")
		response, err := proxy.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != test.want {
			t.Fatalf("%s status = %d, want %d", test.target, response.StatusCode, test.want)
		}
	}

	for range 3 {
		request := <-managerRequests
		if request.Header.Get("Authorization") != "Bearer manager-secret" || request.Header.Get("X-CPA-Management-Key") != "cpa-looking-secret" {
			t.Fatalf("Manager lost credential headers for owned request: %v", request.Header)
		}
	}
	select {
	case request := <-gatewayRequests:
		t.Fatalf("owned request reached Gateway: %s", request.URL.Path)
	default:
	}
}

func TestHandlerKeepsNormalModelTrafficGatewayOwnedWithCredentials(t *testing.T) {
	managerHits := make(chan struct{}, 1)
	gatewayHits := make(chan *http.Request, 1)
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		managerHits <- struct{}{}
		w.WriteHeader(http.StatusTeapot)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHits <- r
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	managerTarget, _ := url.Parse(manager.URL)
	gatewayTarget, _ := url.Parse(gateway.URL)
	classifier := NewOwnershipClassifier(
		ControlMatcherFunc(func(value string) bool { return value == "/control" || strings.HasPrefix(value, "/control/") }),
		ControlMatcherFunc(func(value string) bool { return value == "/retired" || strings.HasPrefix(value, "/retired/") }),
	)
	proxy := httptest.NewServer(NewHandler(classifier, managerTarget, gatewayTarget, log.New(io.Discard, "", 0)))
	defer proxy.Close()
	req, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader("model-payload"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer provider-secret")
	req.Header.Set("X-CPA-Management-Key", "provider-header-looking")
	response, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("model request status = %d", response.StatusCode)
	}
	select {
	case request := <-gatewayHits:
		if request.Header.Get("Authorization") != "Bearer provider-secret" {
			t.Fatalf("Gateway authorization changed: %q", request.Header.Get("Authorization"))
		}
	case <-time.After(time.Second):
		t.Fatal("model request did not reach Gateway")
	}
	select {
	case <-managerHits:
		t.Fatal("normal model request reached Manager")
	default:
	}
}

func newTestProxy(t *testing.T, gatewayURL string) *httptest.Server {
	t.Helper()
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unexpected Manager route", http.StatusTeapot)
	}))
	t.Cleanup(manager.Close)
	managerTarget, err := url.Parse(manager.URL)
	if err != nil {
		t.Fatal(err)
	}
	gatewayTarget, err := url.Parse(gatewayURL)
	if err != nil {
		t.Fatal(err)
	}
	logger := log.New(io.Discard, "", 0)
	return httptest.NewServer(NewHandler(NewTransitionalClassifier(), managerTarget, gatewayTarget, logger))
}

func TestHandlerGatewayStripsCookiesAcrossOrdinaryStreamingAndUpgradeTraffic(t *testing.T) {
	var seen []http.Header
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		if strings.EqualFold(r.Header.Get("Connection"), "upgrade") && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = buf.Flush()
			msg := make([]byte, 4)
			if _, err := io.ReadFull(buf, msg); err == nil {
				_, _ = conn.Write(msg)
			}
			return
		}
		if r.URL.Path == "/v1/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: ok\n\n")
			w.(http.Flusher).Flush()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	// 1. Ordinary inference request
	req, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-4o"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer provider-secret")
	req.Header.Set("Cookie", "CF_Authorization=edge-jwt; cpamp_extra=1")
	req.Header.Set("Cookie2", "$Version=1")
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("ordinary inference status = %d", resp.StatusCode)
	}

	// 2. Streaming SSE request
	streamReq, err := http.NewRequest(http.MethodGet, proxy.URL+"/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	streamReq.Header.Set("Cookie", "CF_Authorization=edge-jwt")
	streamResp, err := proxy.Client().Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	streamBody, _ := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK || !strings.Contains(string(streamBody), "data: ok") {
		t.Fatalf("stream status=%d body=%q", streamResp.StatusCode, string(streamBody))
	}

	// 3. Protocol-upgrade / WebSocket request
	address := strings.TrimPrefix(proxy.URL, "http://")
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(conn, "GET /v1/websocket HTTP/1.1\r\nHost: public.example:18317\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nCookie: CF_Authorization=edge-jwt\r\n\r\n")
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
		t.Fatalf("upgrade statusLine=%q err=%v", statusLine, err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	_, _ = io.WriteString(conn, "ping")
	pong := make([]byte, 4)
	if _, err := io.ReadFull(reader, pong); err != nil || string(pong) != "ping" {
		t.Fatalf("upgrade echo=%q err=%v", string(pong), err)
	}

	if len(seen) != 3 {
		t.Fatalf("gateway saw %d requests, want 3", len(seen))
	}
	for i, hdr := range seen {
		if cookie := hdr.Get("Cookie"); cookie != "" {
			t.Fatalf("gateway request %d leaked Cookie header: %q", i, cookie)
		}
		if cookie2 := hdr.Get("Cookie2"); cookie2 != "" {
			t.Fatalf("gateway request %d leaked Cookie2 header: %q", i, cookie2)
		}
	}
	if got := seen[0].Get("Authorization"); got != "Bearer provider-secret" {
		t.Fatalf("gateway authorization changed: %q", got)
	}
}

func TestHandlerManagerLegPreservesCookies(t *testing.T) {
	managerHits := make(chan string, 1)
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managerHits <- r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("manager request unexpectedly reached gateway")
		w.WriteHeader(http.StatusTeapot)
	}))
	defer gateway.Close()

	managerTarget, _ := url.Parse(manager.URL)
	gatewayTarget, _ := url.Parse(gateway.URL)
	classifier := NewOwnershipClassifier(
		ControlMatcherFunc(func(value string) bool { return value == "/control" || strings.HasPrefix(value, "/control/") }),
		nil,
	)
	proxy := httptest.NewServer(NewHandler(classifier, managerTarget, gatewayTarget, log.New(io.Discard, "", 0)))
	defer proxy.Close()

	req, err := http.NewRequest(http.MethodGet, proxy.URL+"/control/api/v2/operation", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", "CF_Authorization=edge-jwt; session=mgr")
	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("manager status = %d", resp.StatusCode)
	}
	select {
	case got := <-managerHits:
		if got != "CF_Authorization=edge-jwt; session=mgr" {
			t.Fatalf("manager Cookie = %q, want preserved cookie", got)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not reach Manager")
	}
}

func TestHandlerGatewayLegStripsAllForwardingHeadersWithoutUrlScheme(t *testing.T) {
	observed := make(chan http.Header, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gateway.Close()
	proxy := newTestProxy(t, gateway.URL)
	defer proxy.Close()

	req, err := http.NewRequest(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"gpt-4o"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "192.168.1.50:18317"
	req.Header.Set("Forwarded", `for=203.0.113.9;proto=https;host="public.example"`)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Host", "public.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Scheme", "https")
	req.Header.Set("X-Forwarded-Ssl", "on")
	req.Header.Set("X-Url-Scheme", "https")
	req.Header.Set("Front-End-Https", "on")
	req.Header.Set("X-Real-IP", "203.0.113.10")

	resp, err := proxy.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("gateway status = %d, want 204", resp.StatusCode)
	}

	got := <-observed
	for _, stripped := range []string{
		"Forwarded",
		"X-Real-IP",
		"X-Url-Scheme",
		"Front-End-Https",
		"X-Forwarded-Scheme",
		"X-Forwarded-Ssl",
	} {
		if values := got.Values(stripped); len(values) != 0 {
			t.Fatalf("gateway leg leaked %s: %v", stripped, values)
		}
	}
	if strings.Contains(got.Get("X-Forwarded-For"), "203.0.113.9") || net.ParseIP(strings.TrimSpace(got.Get("X-Forwarded-For"))) == nil {
		t.Fatalf("rebuilt X-Forwarded-For = %q", got.Get("X-Forwarded-For"))
	}
	if got.Get("X-Forwarded-Host") != "192.168.1.50:18317" || got.Get("X-Forwarded-Proto") != "http" {
		t.Fatalf("rebuilt gateway forwarding headers: host=%q proto=%q", got.Get("X-Forwarded-Host"), got.Get("X-Forwarded-Proto"))
	}
}

func TestHandlerManagerLegPropagatesOuterNonPlainHTTPScheme(t *testing.T) {
	observed := make(chan http.Header, 1)
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed <- r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("manager request unexpectedly reached gateway")
		w.WriteHeader(http.StatusTeapot)
	}))
	defer gateway.Close()

	managerTarget, _ := url.Parse(manager.URL)
	gatewayTarget, _ := url.Parse(gateway.URL)
	proxy := httptest.NewServer(NewHandler(
		NewTransitionalClassifier(),
		managerTarget,
		gatewayTarget,
		log.New(io.Discard, "", 0),
	))
	defer proxy.Close()

	cases := []struct {
		name          string
		host          string
		headers       map[string][]string
		wantUrlScheme string
	}{
		{
			name:          "plain lan http without outer headers leaves x-url-scheme absent",
			host:          "192.168.1.50:18317",
			headers:       nil,
			wantUrlScheme: "",
		},
		{
			name: "plain lan http outer x-forwarded-proto http and matching host leaves x-url-scheme absent",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Proto":  {"http"},
				"X-Forwarded-Scheme": {"HTTP"},
				"X-Url-Scheme":       {"http"},
				"Front-End-Https":    {"off"},
				"X-Forwarded-Ssl":    {"OFF"},
				"X-Forwarded-Host":   {"192.168.1.50:18317"},
			},
			wantUrlScheme: "",
		},
		{
			name: "plain lan http valid rfc7239 forwarded proto http and matching quoted host leaves x-url-scheme absent",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {`for=192.168.1.10;by=_edge;proto=http;host="192.168.1.50:18317"`},
			},
			wantUrlScheme: "",
		},
		{
			name: "plain lan http default port 80 normalization leaves x-url-scheme absent",
			host: "192.168.1.50:80",
			headers: map[string][]string{
				"X-Forwarded-Proto": {"http"},
				"X-Forwarded-Host":  {"192.168.1.50"},
			},
			wantUrlScheme: "",
		},
		{
			name: "outer x-forwarded-proto https sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Proto": {"https"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer multi-hop x-forwarded-proto https then http sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Proto": {"https, http"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer x-forwarded-scheme https sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Scheme": {"https"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer x-url-scheme https sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Url-Scheme": {"https"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer front-end-https on sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Front-End-Https": {"on"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer x-forwarded-ssl on sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Ssl": {"on"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer rfc7239 forwarded proto https sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {"for=203.0.113.10;proto=https"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer malformed rfc7239 forwarded header sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {"malformed-token"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer rfc7239 forwarded unquoted separator sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {"for=192.168.1.10:8080;proto=http"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer rfc7239 forwarded duplicate param sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {"proto=http;PROTO=http"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer conflicting x-forwarded-host sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"X-Forwarded-Host": {"cpamp.example.com"},
			},
			wantUrlScheme: "https",
		},
		{
			name: "outer conflicting rfc7239 forwarded host sets x-url-scheme https",
			host: "192.168.1.50:18317",
			headers: map[string][]string{
				"Forwarded": {`for=203.0.113.10;proto=http;host="cpamp.example.com"`},
			},
			wantUrlScheme: "https",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, proxy.URL+"/v0/resource/plugins/demo/index.html", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = tc.host
			for k, vals := range tc.headers {
				for _, v := range vals {
					req.Header.Add(k, v)
				}
			}
			resp, err := proxy.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			got := <-observed
			if gotScheme := got.Get("X-Url-Scheme"); gotScheme != tc.wantUrlScheme {
				t.Fatalf("X-Url-Scheme = %q, want %q", gotScheme, tc.wantUrlScheme)
			}
			for _, stripped := range []string{"Forwarded", "Front-End-Https", "X-Forwarded-Scheme", "X-Forwarded-Ssl"} {
				if values := got.Values(stripped); len(values) != 0 {
					t.Fatalf("raw outer %s leaked to Manager: %v", stripped, values)
				}
			}
			if got.Get("X-Forwarded-Proto") != "http" {
				t.Fatalf("rebuilt X-Forwarded-Proto = %q, want http", got.Get("X-Forwarded-Proto"))
			}
			if got.Get("X-Forwarded-Host") != tc.host {
				t.Fatalf("rebuilt X-Forwarded-Host = %q, want %q", got.Get("X-Forwarded-Host"), tc.host)
			}
		})
	}
}

func TestHandlerIngressToManagerPluginResourceFailsClosedOnOuterTLS(t *testing.T) {
	// Simulates Manager's unconfigured LAN-HTTP plugin resource admission
	// (no CPAMP_PUBLIC_ORIGIN, private LAN IP Host, Sec-Fetch-* absent unless
	// provided, checking X-Forwarded-Proto / X-Forwarded-Scheme / X-Url-Scheme /
	// Front-End-Https / X-Forwarded-Ssl / X-Forwarded-Host / Forwarded).
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")) != "" {
			if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "same-origin") &&
				!strings.EqualFold(r.Header.Get("Sec-Fetch-Dest"), "iframe") {
				http.Error(w, "rejected by fetch metadata", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms")
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.TLS != nil || !outerForwardingConsistentWithPlainHTTP(r.Header, r.Host) {
			http.Error(w, "rejected by non-secure origin check", http.StatusForbidden)
			return
		}
		if strings.TrimSpace(r.Header.Get("Accept")) == "" {
			http.Error(w, "missing accept", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms")
		w.WriteHeader(http.StatusOK)
	}))
	defer manager.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("plugin resource unexpectedly routed to gateway")
		w.WriteHeader(http.StatusTeapot)
	}))
	defer gateway.Close()

	managerTarget, _ := url.Parse(manager.URL)
	gatewayTarget, _ := url.Parse(gateway.URL)
	proxy := httptest.NewServer(NewHandler(
		NewTransitionalClassifier(),
		managerTarget,
		gatewayTarget,
		log.New(io.Discard, "", 0),
	))
	defer proxy.Close()

	const htmlAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

	cases := []struct {
		name       string
		headers    map[string]string
		wantStatus int
	}{
		{
			name:       "plain lan http without outer tls headers succeeds with 200",
			headers:    map[string]string{"Accept": htmlAccept},
			wantStatus: http.StatusOK,
		},
		{
			name: "plain lan http with outer x-forwarded-proto http succeeds with 200",
			headers: map[string]string{
				"Accept":            htmlAccept,
				"X-Forwarded-Proto": "http",
				"X-Forwarded-Host":  "192.168.1.50:18317",
			},
			wantStatus: http.StatusOK,
		},
		{
			name: "outer x-forwarded-proto https without sec-fetch fails closed with 403",
			headers: map[string]string{
				"Accept":            htmlAccept,
				"X-Forwarded-Proto": "https",
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "outer forwarded proto https without sec-fetch fails closed with 403",
			headers: map[string]string{
				"Accept":    htmlAccept,
				"Forwarded": "for=203.0.113.10;proto=https",
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "outer conflicting x-forwarded-host without sec-fetch fails closed with 403",
			headers: map[string]string{
				"Accept":           htmlAccept,
				"X-Forwarded-Host": "cpamp.example.com",
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "outer x-forwarded-proto https with valid sec-fetch-site iframe succeeds with 200",
			headers: map[string]string{
				"Accept":            htmlAccept,
				"X-Forwarded-Proto": "https",
				"Sec-Fetch-Site":    "same-origin",
				"Sec-Fetch-Dest":    "iframe",
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, proxy.URL+"/v0/resource/plugins/demo/index.html", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = "192.168.1.50:18317"
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			resp, err := proxy.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
		})
	}
}

func TestOuterForwardingConsistentWithPlainHTTPMatrix(t *testing.T) {
	if !outerForwardingConsistentWithPlainHTTP(nil, "192.168.1.50:18317") {
		t.Fatal("nil header must be consistent with plain HTTP")
	}

	cases := []struct {
		name    string
		rawHost string
		headers map[string][]string
		want    bool
	}{
		{
			name:    "empty headers on plain host allowed",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{},
			want:    true,
		},
		{
			name:    "ipv6 ula matching forwarded host allowed",
			rawHost: "[fd00::1]:18317",
			headers: map[string][]string{
				"X-Forwarded-Proto": {"http"},
				"X-Forwarded-Host":  {"[FD00:0:0::1]:18317"},
				"Forwarded":         {`for="[fd00::2]:9000";proto=http;host="[fd00::1]:18317"`},
			},
			want: true,
		},
		{
			name:    "empty x-forwarded-proto rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"X-Forwarded-Proto": {""}},
			want:    false,
		},
		{
			name:    "trailing comma x-url-scheme rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"X-Url-Scheme": {"http, "}},
			want:    false,
		},
		{
			name:    "empty front-end-https rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"Front-End-Https": {""}},
			want:    false,
		},
		{
			name:    "x-forwarded-host with empty request host rejected",
			rawHost: "",
			headers: map[string][]string{"X-Forwarded-Host": {"192.168.1.50:18317"}},
			want:    false,
		},
		{
			name:    "x-forwarded-host trailing comma rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"X-Forwarded-Host": {"192.168.1.50:18317, "}},
			want:    false,
		},
		{
			name:    "forwarded unclosed quote rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"Forwarded": {`for="192.168.1.10;proto=http`}},
			want:    false,
		},
		{
			name:    "forwarded multi-element with second hop https rejected",
			rawHost: "192.168.1.50:18317",
			headers: map[string][]string{"Forwarded": {"for=203.0.113.1;proto=https, for=192.168.1.1;proto=http"}},
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := http.Header{}
			for k, vals := range tc.headers {
				for _, v := range vals {
					hdr.Add(k, v)
				}
			}
			if got := outerForwardingConsistentWithPlainHTTP(hdr, tc.rawHost); got != tc.want {
				t.Fatalf("outerForwardingConsistentWithPlainHTTP() = %v, want %v", got, tc.want)
			}
		})
	}
}

func assertSingleNoIndexRobotsTag(t *testing.T, hdr http.Header) {
	t.Helper()
	want := []string{noIndexRobotsTag}
	if got := hdr.Values(robotsTagHeader); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s values = %v, want %v", robotsTagHeader, got, want)
	}
}

func TestHandlerResponsesCarrySingleNoIndexRobotsTag(t *testing.T) {
	t.Run("proxying Manager with existing X-Robots-Tag never duplicates header", func(t *testing.T) {
		manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add(robotsTagHeader, "index, follow")
			w.Header().Add(robotsTagHeader, noIndexRobotsTag)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok")
		}))
		defer manager.Close()
		gateway := httptest.NewServer(http.NotFoundHandler())
		defer gateway.Close()

		managerTarget, _ := url.Parse(manager.URL)
		gatewayTarget, _ := url.Parse(gateway.URL)
		proxy := httptest.NewServer(NewHandler(NewTransitionalClassifier(), managerTarget, gatewayTarget, log.New(io.Discard, "", 0)))
		defer proxy.Close()

		resp, err := proxy.Client().Get(proxy.URL + "/v0/management/config")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, resp.Header)
	})

	t.Run("proxying Gateway without X-Robots-Tag injects single value", func(t *testing.T) {
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		defer gateway.Close()
		proxy := newTestProxy(t, gateway.URL)
		defer proxy.Close()

		resp, err := proxy.Client().Get(proxy.URL + "/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", resp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, resp.Header)
	})

	t.Run("RouteDeny 404, pre-commit Bootstrap 303, 503 pending, 502 upstream error, and 101 upgrade", func(t *testing.T) {
		manager := httptest.NewServer(http.NotFoundHandler())
		defer manager.Close()
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Connection"), "upgrade") && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				conn, buf, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Errorf("hijack: %v", err)
					return
				}
				defer conn.Close()
				_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
				_ = buf.Flush()
				msg := make([]byte, 4)
				if _, err := io.ReadFull(buf, msg); err == nil {
					_, _ = conn.Write(msg)
				}
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer gateway.Close()
		deadGateway := httptest.NewServer(http.NotFoundHandler())
		deadURL, _ := url.Parse(deadGateway.URL)
		deadGateway.Close()

		managerTarget, _ := url.Parse(manager.URL)
		gatewayTarget, _ := url.Parse(gateway.URL)

		// 1. RouteDeny 404
		classifier := NewOwnershipClassifier(
			ControlMatcherFunc(func(value string) bool { return value == "/control" || strings.HasPrefix(value, "/control/") }),
			ControlMatcherFunc(func(value string) bool { return value == "/retired" || strings.HasPrefix(value, "/retired/") }),
		)
		denyProxy := httptest.NewServer(NewHandler(classifier, managerTarget, gatewayTarget, log.New(io.Discard, "", 0)))
		defer denyProxy.Close()
		denyResp, err := denyProxy.Client().Get(denyProxy.URL + "/retired/control")
		if err != nil {
			t.Fatal(err)
		}
		_ = denyResp.Body.Close()
		if denyResp.StatusCode != http.StatusNotFound {
			t.Fatalf("RouteDeny status = %d, want 404", denyResp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, denyResp.Header)

		// 2. Pre-commit Bootstrap 303 redirect and 503 gateway pending
		freshHandler := NewFreshHandler(&FreshRoutes{}, managerTarget, gatewayTarget, log.New(io.Discard, "", 0), nil)
		posture := PreFreshBootstrap
		freshHandler.EnablePreFreshPosture(func(context.Context) PreFreshPosture { return posture })
		freshSrv := httptest.NewServer(freshHandler)
		defer freshSrv.Close()
		noRedirectClient := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}

		navReq, err := http.NewRequest(http.MethodGet, freshSrv.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		navReq.Header.Set("Accept", "text/html")
		navResp, err := noRedirectClient.Do(navReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = navResp.Body.Close()
		if navResp.StatusCode != http.StatusSeeOther || navResp.Header.Get("Location") != FixedBootstrapUIPath {
			t.Fatalf("bootstrap redirect status=%d location=%q", navResp.StatusCode, navResp.Header.Get("Location"))
		}
		assertSingleNoIndexRobotsTag(t, navResp.Header)

		posture = PreFreshPendingClosed
		pendingResp, err := noRedirectClient.Get(freshSrv.URL + "/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		_ = pendingResp.Body.Close()
		if pendingResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("pending status = %d, want 503", pendingResp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, pendingResp.Header)

		// 3. privateChat 503 deny
		freshHandler.chat = newPrivateChat(manager.URL, gateway.URL)
		chatResp, err := noRedirectClient.Post(freshSrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = chatResp.Body.Close()
		if chatResp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("privateChat deny status = %d, want 503", chatResp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, chatResp.Header)

		// 4. 502 upstream error
		badProxy := httptest.NewServer(NewHandler(NewTransitionalClassifier(), managerTarget, deadURL, log.New(io.Discard, "", 0)))
		defer badProxy.Close()
		badResp, err := badProxy.Client().Get(badProxy.URL + "/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadGateway {
			t.Fatalf("dead upstream status = %d, want 502", badResp.StatusCode)
		}
		assertSingleNoIndexRobotsTag(t, badResp.Header)

		// 5. WebSocket 101 upgrade passes cleanly without injecting X-Robots-Tag
		wsProxy := newTestProxy(t, gateway.URL)
		defer wsProxy.Close()
		address := strings.TrimPrefix(wsProxy.URL, "http://")
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = io.WriteString(conn, "GET /v1/websocket HTTP/1.1\r\nHost: "+address+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		reader := bufio.NewReader(conn)
		statusLine, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(statusLine, "101 Switching Protocols") {
			t.Fatalf("upgrade statusLine=%q err=%v", statusLine, err)
		}
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\r\n" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), strings.ToLower(robotsTagHeader)+":") {
				t.Fatalf("unexpected X-Robots-Tag on 101 upgrade: %q", line)
			}
		}
		_, _ = io.WriteString(conn, "ping")
		pong := make([]byte, 4)
		if _, err := io.ReadFull(reader, pong); err != nil || string(pong) != "ping" {
			t.Fatalf("upgrade echo=%q err=%v", string(pong), err)
		}
	})
}
