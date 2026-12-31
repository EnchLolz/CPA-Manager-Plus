package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/seakee/cpa-manager-plus/apps/ingress/internal/ingress"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultAddr               = "0.0.0.0:18317"
	defaultManagerURL         = "http://cpamp-manager:18317"
	defaultGatewayURL         = "http://cpamp-runtime:8317"
	defaultIngressControlAddr = "127.0.0.1:9082"
	defaultShutdownTimeout    = 10 * time.Second
)

type config struct {
	addr                string
	managerURL          *url.URL
	gatewayURL          *url.URL
	controlAddr         string
	controlListenFD     int
	controlToken        string
	requireControlToken bool
	disableGateway      bool
	shutdownTimeout     time.Duration
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-version", "version":
			_, _ = fmt.Fprintln(os.Stdout, "cpamp-ingress")
			return
		case "-h", "--help", "help":
			_, _ = fmt.Fprintln(os.Stdout, "Usage: cpamp-ingress [--version|--help]")
			return
		}
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		log.Fatalf("configure CPAMP Ingress: %v", err)
	}
	logger := log.New(os.Stderr, "cpamp-ingress: ", log.LstdFlags)
	fresh := &ingress.FreshRoutes{}
	authorityToken := ""
	if cfg.requireControlToken {
		authorityToken = cfg.controlToken
	}
	authoritySignal := managerFreshAuthoritySignalWithToken(cfg.managerURL, authorityToken)
	authority := func(ctx context.Context) (ingress.FreshAuthority, error) {
		reply, _, err := authoritySignal(ctx)
		return reply, err
	}
	posture := managerPreFreshPosture(authoritySignal)
	legacyGateway := func(ctx context.Context) bool {
		if cfg.disableGateway {
			return false
		}
		return posture(ctx) == ingress.PreFreshLegacyGateway
	}
	handler := ingress.NewFreshHandler(fresh, cfg.managerURL, cfg.gatewayURL, logger, legacyGateway)
	if cfg.disableGateway {
		handler.EnablePreFreshPosture(func(ctx context.Context) ingress.PreFreshPosture {
			if posture(ctx) == ingress.PreFreshBootstrap {
				return ingress.PreFreshBootstrap
			}
			return ingress.PreFreshPendingClosed
		})
		handler.EnableFreshGatewayAdmission(func(context.Context) bool {
			return false
		})
	} else {
		handler.EnablePreFreshPosture(posture)
		// Fresh Gateway traffic opens only on a current, consistently bound private
		// Manager admission answer. Legacy 204 passthrough above is unchanged.
		handler.EnableFreshGatewayAdmission(ingress.NewGatewayAdmitter(fresh, authority, ingress.DefaultGatewayAdmissionTTL).Admitted)
	}
	s2a, s2b := os.Getenv("CPAMP_PRIVATE_S2A_CHAT") == "1", os.Getenv("CPAMP_PRIVATE_S2B_CHAT") == "1"
	if s2a && s2b {
		logger.Fatal("conflicting private chat profiles")
	}
	if s2b && !handler.EnablePrivateS2BChat(cfg.managerURL, cfg.gatewayURL, os.Getenv("CPAMP_PRIVATE_S2B_MODEL")) {
		logger.Fatal("invalid private S2-B startup fixture")
	}
	if s2a {
		handler.EnablePrivateChat(cfg.managerURL, cfg.gatewayURL)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	drainCtx, triggerDrain := context.WithCancel(ctx)
	defer triggerDrain()

	tracker := newDrainTracker(handler)
	control := &http.Server{
		Addr: cfg.controlAddr,
		Handler: fresh.ControlHandlerWithOptions(freshRoutingOnly(authority), ingress.ControlHandlerOptions{
			DrainToken:              cfg.controlToken,
			RoutingToken:            cfg.controlToken,
			RequireTokenForLoopback: cfg.requireControlToken,
			OnDrain:                 triggerDrain,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}
	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           tracker,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	var controlListener net.Listener
	if cfg.controlListenFD > 0 {
		ln, err := inheritedControlListener(cfg.controlListenFD)
		if err != nil {
			logger.Fatalf("configure inherited control listener: %v", err)
		}
		controlListener = ln
	}

	result := make(chan error, 2)
	go func() {
		if controlListener != nil {
			result <- control.Serve(controlListener)
			return
		}
		result <- control.ListenAndServe()
	}()
	go func() {
		logger.Printf("listening on %s", cfg.addr)
		result <- server.ListenAndServe()
	}()

	select {
	case err := <-result:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("serve: %v", err)
		}
	case <-drainCtx.Done():
		if err := drainServers(context.Background(), cfg.shutdownTimeout, server, control, tracker); err != nil {
			logger.Fatalf("shutdown: %v", err)
		}
	}
}

func loadConfig(getenv func(string) string) (config, error) {
	return loadConfigWithBuild(getenv)
}

func loadConfigWithBuild(getenv func(string) string) (config, error) {
	addr := strings.TrimSpace(getenv("CPAMP_INGRESS_ADDR"))
	if addr == "" {
		addr = defaultAddr
	}
	managerURL, err := parseUpstream("CPAMP_MANAGER_URL", getenv("CPAMP_MANAGER_URL"), defaultManagerURL)
	if err != nil {
		return config{}, err
	}
	gatewayURL, err := parseUpstream("CPAMP_GATEWAY_URL", getenv("CPAMP_GATEWAY_URL"), defaultGatewayURL)
	if err != nil {
		return config{}, err
	}
	controlAddr := strings.TrimSpace(getenv("CPAMP_INGRESS_CONTROL_ADDR"))
	if controlAddr == "" {
		controlAddr = defaultIngressControlAddr
	}
	controlToken, err := loadControlToken(getenv)
	if err != nil {
		return config{}, err
	}
	requireControlToken, err := parseStrictBoolEnv("CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN", getenv("CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN"))
	if err != nil {
		return config{}, err
	}
	disableGateway, err := parseStrictBoolEnv("CPAMP_INGRESS_DISABLE_GATEWAY", getenv("CPAMP_INGRESS_DISABLE_GATEWAY"))
	if err != nil {
		return config{}, err
	}
	controlListenFD, err := parseControlListenFD(getenv("CPAMP_INGRESS_CONTROL_LISTEN_FD"))
	if err != nil {
		return config{}, err
	}
	if err := validateControlAddrAuthWithRequirement(controlAddr, controlToken, requireControlToken); err != nil {
		return config{}, err
	}
	shutdownTimeout, err := parseShutdownTimeout(getenv("CPAMP_INGRESS_SHUTDOWN_TIMEOUT"))
	if err != nil {
		return config{}, err
	}
	return config{
		addr:                addr,
		managerURL:          managerURL,
		gatewayURL:          gatewayURL,
		controlAddr:         controlAddr,
		controlListenFD:     controlListenFD,
		controlToken:        controlToken,
		requireControlToken: requireControlToken,
		disableGateway:      disableGateway,
		shutdownTimeout:     shutdownTimeout,
	}, nil
}

func parseStrictBoolEnv(name, raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 0, 1, true, or false (got %q)", name, raw)
	}
}

func parseControlListenFD(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	fd, err := strconv.Atoi(trimmed)
	if err != nil || fd < 3 {
		return 0, fmt.Errorf("CPAMP_INGRESS_CONTROL_LISTEN_FD must be an inherited file descriptor >= 3 (got %q)", raw)
	}
	return fd, nil
}

func inheritedControlListener(fd int) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), "cpamp-ingress-control-listener")
	if f == nil {
		return nil, fmt.Errorf("invalid inherited control listener fd %d", fd)
	}
	defer f.Close()
	ln, err := net.FileListener(f)
	if err != nil {
		return nil, fmt.Errorf("adopt inherited control listener fd %d: %w", fd, err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		_ = ln.Close()
		return nil, fmt.Errorf("inherited control listener must be a loopback TCP socket (got %v)", ln.Addr())
	}
	return ln, nil
}

func loadControlToken(getenv func(string) string) (string, error) {
	if token := strings.TrimSpace(getenv("CPAMP_INGRESS_CONTROL_TOKEN")); token != "" {
		return token, nil
	}
	tokenFile := strings.TrimSpace(getenv("CPAMP_INGRESS_CONTROL_TOKEN_FILE"))
	if tokenFile == "" {
		return "", nil
	}
	return readPrivateControlTokenFile(tokenFile)
}

// validateControlAddrAuth fails closed when the private routing control
// listener is reachable from a non-loopback address without a shared control
// token. A loopback bind keeps the historical unauthenticated local probe
// contract that the native launcher and upgrade scripts rely on; any broader
// bind must be paired with CPAMP_INGRESS_CONTROL_TOKEN so a network peer cannot
// read or project the Fresh routing authority.
func validateControlAddrAuth(controlAddr, controlToken string) error {
	return validateControlAddrAuthWithRequirement(controlAddr, controlToken, false)
}

func validateControlAddrAuthWithRequirement(controlAddr, controlToken string, requireTokenForLoopback bool) error {
	host, _, err := net.SplitHostPort(controlAddr)
	if err != nil {
		// An unparseable address would be rejected by ListenAndServe anyway;
		// fail closed here rather than guessing whether it is loopback.
		return fmt.Errorf("CPAMP_INGRESS_CONTROL_ADDR must be a host:port address: %q", controlAddr)
	}
	if strings.TrimSpace(controlToken) != "" {
		return nil
	}
	if requireTokenForLoopback {
		return errors.New("CPAMP_INGRESS_CONTROL_TOKEN or CPAMP_INGRESS_CONTROL_TOKEN_FILE is required when CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN is enabled")
	}
	if isLoopbackControlHost(host) {
		return nil
	}
	return errors.New("CPAMP_INGRESS_CONTROL_TOKEN is required when CPAMP_INGRESS_CONTROL_ADDR is non-loopback")
}

func isLoopbackControlHost(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func parseShutdownTimeout(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultShutdownTimeout, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil || timeout <= 0 {
		return 0, errors.New("CPAMP_INGRESS_SHUTDOWN_TIMEOUT must be a positive duration")
	}
	return timeout, nil
}

func drainServers(parent context.Context, timeout time.Duration, server, control *http.Server, tracker *drainTracker) error {
	shutdownCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	err := server.Shutdown(shutdownCtx)
	if tracker != nil {
		if waitErr := tracker.Wait(shutdownCtx); err == nil {
			err = waitErr
		}
	}
	if control != nil {
		_ = control.Shutdown(shutdownCtx)
	}
	return err
}

type drainTracker struct {
	next     http.Handler
	wg       sync.WaitGroup
	mu       sync.Mutex
	hijacked map[net.Conn]struct{}
}

func newDrainTracker(next http.Handler) *drainTracker {
	return &drainTracker{
		next:     next,
		hijacked: make(map[net.Conn]struct{}),
	}
}

func (d *drainTracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.wg.Add(1)
	defer d.wg.Done()
	d.next.ServeHTTP(&drainResponseWriter{ResponseWriter: w, tracker: d}, r)
}

func (d *drainTracker) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		d.closeHijacked()
		return ctx.Err()
	}
}

func (d *drainTracker) trackHijacked(conn net.Conn) net.Conn {
	d.wg.Add(1)
	wrapped := &trackedConn{Conn: conn, tracker: d}
	d.mu.Lock()
	d.hijacked[wrapped] = struct{}{}
	d.mu.Unlock()
	return wrapped
}

func (d *drainTracker) releaseHijacked(conn net.Conn) {
	d.mu.Lock()
	_, ok := d.hijacked[conn]
	if ok {
		delete(d.hijacked, conn)
	}
	d.mu.Unlock()
	if ok {
		d.wg.Done()
	}
}

func (d *drainTracker) closeHijacked() {
	d.mu.Lock()
	conns := make([]net.Conn, 0, len(d.hijacked))
	for conn := range d.hijacked {
		conns = append(conns, conn)
	}
	d.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

type drainResponseWriter struct {
	http.ResponseWriter
	tracker *drainTracker
}

func (w *drainResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *drainResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, nil, err
	}
	return w.tracker.trackHijacked(conn), rw, nil
}

func (w *drainResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

type trackedConn struct {
	net.Conn
	tracker   *drainTracker
	closeOnce sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() {
		c.tracker.releaseHijacked(c)
	})
	return err
}

var (
	errLegacyManager      = errors.New("Manager is serving the legacy application")
	errPreCommitAuthority = errors.New("Manager has no Fresh routing checkpoint yet")
)

// Only the fully started legacy Manager serves 204 on the existing private
// authority endpoint. Unknown/Fresh/startup/error responses never open Gateway.
// Retain this process-local mode observation for legacy Manager-outage continuity;
// an Ingress restart must obtain it again. Fresh admission cannot replace an
// initialized legacy store through normal startup.
func managerLegacyGateway(authority func(context.Context) (ingress.FreshAuthority, error)) func(context.Context) bool {
	posture := managerPreFreshPosture(func(ctx context.Context) (ingress.FreshAuthority, bool, error) {
		reply, err := authority(ctx)
		return reply, false, err
	})
	return func(ctx context.Context) bool {
		return posture(ctx) == ingress.PreFreshLegacyGateway
	}
}

func managerPreFreshPosture(authority func(context.Context) (ingress.FreshAuthority, bool, error)) func(context.Context) ingress.PreFreshPosture {
	var confirmed atomic.Bool
	return func(ctx context.Context) ingress.PreFreshPosture {
		if confirmed.Load() {
			return ingress.PreFreshLegacyGateway
		}
		reply, bootstrapUI, err := authority(ctx)
		switch {
		case errors.Is(err, errLegacyManager):
			confirmed.Store(true)
			return ingress.PreFreshLegacyGateway
		case errors.Is(err, errPreCommitAuthority):
			return ingress.PreFreshBootstrap
		case err == nil && reply.FreshRouteState.Valid() && !reply.Committed && bootstrapUI:
			return ingress.PreFreshBootstrap
		default:
			return ingress.PreFreshPendingClosed
		}
	}
}

// freshRoutingOnly narrows the private authority client to the durable routing
// projection. Gateway admission is a read-only posture and never enters a
// routing write or the control listener.
func freshRoutingOnly(authority func(context.Context) (ingress.FreshAuthority, error)) func(context.Context) (ingress.FreshRouteState, error) {
	return func(ctx context.Context) (ingress.FreshRouteState, error) {
		reply, err := authority(ctx)
		return reply.FreshRouteState, err
	}
}

func managerFreshAuthority(managerURL *url.URL) func(context.Context) (ingress.FreshAuthority, error) {
	signal := managerFreshAuthoritySignal(managerURL)
	return func(ctx context.Context) (ingress.FreshAuthority, error) {
		reply, _, err := signal(ctx)
		return reply, err
	}
}

func managerFreshAuthoritySignal(managerURL *url.URL) func(context.Context) (ingress.FreshAuthority, bool, error) {
	return managerFreshAuthoritySignalWithToken(managerURL, "")
}

func managerFreshAuthoritySignalWithToken(managerURL *url.URL, bearerToken string) func(context.Context) (ingress.FreshAuthority, bool, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	endpoint := *managerURL
	endpoint.Path = ingress.FreshRoutingAuthorityPath
	endpoint.RawPath = ""
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	token := strings.TrimSpace(bearerToken)
	return func(ctx context.Context) (ingress.FreshAuthority, bool, error) {
		var payload struct {
			ingress.FreshAuthority
			BootstrapUI *bool `json:"bootstrapUI,omitempty"`
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return ingress.FreshAuthority{}, false, err
		}
		req.Header.Set("Cache-Control", "no-store")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			return ingress.FreshAuthority{}, false, err
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNoContent {
			return ingress.FreshAuthority{}, false, errLegacyManager
		}
		if res.StatusCode == http.StatusNotFound {
			if decodesPreCommitBootstrapSignal(res) {
				return ingress.FreshAuthority{}, false, errPreCommitAuthority
			}
			return ingress.FreshAuthority{}, false, errors.New("Manager routing authority not found")
		}
		if res.StatusCode != http.StatusOK {
			return ingress.FreshAuthority{}, false, fmt.Errorf("Manager routing authority unavailable: status %d", res.StatusCode)
		}
		decoder := json.NewDecoder(io.LimitReader(res.Body, 8192))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil {
			return ingress.FreshAuthority{}, false, err
		}
		var trailing any
		if decoder.Decode(&trailing) != io.EOF {
			return ingress.FreshAuthority{}, false, errors.New("Manager routing authority returned trailing data")
		}
		bootstrapUI := payload.BootstrapUI != nil && *payload.BootstrapUI
		return payload.FreshAuthority, bootstrapUI, nil
	}
}

const maxPreCommitBootstrapSignalBytes = 256

func decodesPreCommitBootstrapSignal(res *http.Response) bool {
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPreCommitBootstrapSignalBytes+1))
	if err != nil || len(body) > maxPreCommitBootstrapSignalBytes {
		return false
	}
	var signal struct {
		BootstrapUI bool `json:"bootstrapUI"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&signal); err != nil || !signal.BootstrapUI {
		return false
	}
	var trailing any
	return errors.Is(decoder.Decode(&trailing), io.EOF)
}

func parseUpstream(name, value, fallback string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = fallback
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("%s must be an http origin without credentials, path, query, or fragment", name)
	}
	parsed.Path = ""
	return parsed, nil
}
