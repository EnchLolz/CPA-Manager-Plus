package protocol

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/artifact"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/readiness"
)

const testRuntimeToken = "runtime-token"

func TestHandshake(t *testing.T) {
	h := newTestHandler(t)
	response := request(t, h, http.MethodGet, handshakePath, testRuntimeToken)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	assertJSONHeaders(t, response)
	var got map[string]any
	decodeResponse(t, response, &got)
	want := map[string]any{
		"protocolVersion":   "v1",
		"runtimeIdentity":   "runtime-01",
		"runtimeGeneration": float64(7),
		"capabilities":      []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("handshake = %#v, want %#v", got, want)
	}
}

func TestStatusDoesNotInventCPAObservation(t *testing.T) {
	h := newTestHandler(t)
	response := request(t, h, http.MethodGet, statusPath, testRuntimeToken)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	assertJSONHeaders(t, response)
	var got map[string]any
	decodeResponse(t, response, &got)
	want := map[string]any{
		"protocolVersion":    "v1",
		"runtimeIdentity":    "runtime-01",
		"runtimeGeneration":  float64(7),
		"state":              "unknown",
		"cpaObservedVersion": "",
		"capabilities":       []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runtime status = %#v, want %#v", got, want)
	}
	if _, ok := got["runtimeMode"]; ok {
		t.Fatal("runtime status included Manager-owned runtimeMode")
	}
}

func TestEndpointsRequireBearerToken(t *testing.T) {
	h := newTestHandler(t)
	tests := []struct {
		name          string
		target        string
		authorization string
	}{
		{name: "missing", target: handshakePath},
		{name: "wrong token", target: handshakePath, authorization: "Bearer wrong-token"},
		{name: "wrong scheme", target: handshakePath, authorization: "Basic " + testRuntimeToken},
		{name: "extra value", target: handshakePath, authorization: "Bearer " + testRuntimeToken + " extra"},
		{name: "query token", target: statusPath + "?token=" + testRuntimeToken},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.target, nil)
			if test.authorization != "" {
				req.Header.Set("Authorization", test.authorization)
			}
			response := httptest.NewRecorder()
			h.ServeHTTP(response, req)

			if response.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			assertJSONHeaders(t, response)
			if got := response.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Fatalf("WWW-Authenticate = %q", got)
			}
			if strings.Contains(response.Body.String(), testRuntimeToken) {
				t.Fatal("response exposed runtime token")
			}
			assertErrorCode(t, response, "unauthorized")
		})
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	h := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, handshakePath, nil)
	req.Header.Set("Authorization", "bearer "+testRuntimeToken)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestEndpointMethodAndPathErrorsAreJSON(t *testing.T) {
	h := newTestHandler(t)

	methodResponse := request(t, h, http.MethodPost, statusPath, testRuntimeToken)
	if methodResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method status = %d", methodResponse.Code)
	}
	assertJSONHeaders(t, methodResponse)
	if got := methodResponse.Header().Get("Allow"); got != http.MethodGet {
		t.Fatalf("Allow = %q", got)
	}
	assertErrorCode(t, methodResponse, "method_not_allowed")

	notFoundResponse := request(t, h, http.MethodGet, "/v1/runtime/unknown", testRuntimeToken)
	if notFoundResponse.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d", notFoundResponse.Code)
	}
	assertJSONHeaders(t, notFoundResponse)
	assertErrorCode(t, notFoundResponse, "not_found")
}

func TestNewHandlerValidatesProtocolIdentity(t *testing.T) {
	tests := []struct {
		name   string
		config Config
		want   string
	}{
		{
			name:   "missing identity",
			config: Config{RuntimeGeneration: 1, Token: testRuntimeToken},
			want:   "runtime identity is required",
		},
		{
			name:   "zero generation",
			config: Config{RuntimeIdentity: "runtime-01", Token: testRuntimeToken},
			want:   "runtime generation must be greater than zero",
		},
		{
			name:   "missing token",
			config: Config{RuntimeIdentity: "runtime-01", RuntimeGeneration: 1},
			want:   "runtime token is required",
		},
		{
			name:   "token whitespace",
			config: Config{RuntimeIdentity: "runtime-01", RuntimeGeneration: 1, Token: "token value"},
			want:   "runtime token must not contain whitespace",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewHandler(test.config)
			if err == nil || err.Error() != test.want {
				t.Fatalf("NewHandler() error = %v, want %q", err, test.want)
			}
		})
	}
}

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	h, err := NewHandler(Config{
		RuntimeIdentity:   " runtime-01 ",
		RuntimeGeneration: 7,
		Token:             testRuntimeToken,
	})
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	return h
}

func request(t *testing.T, h http.Handler, method string, target string, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	return response
}

func assertJSONHeaders(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := response.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
}

func decodeResponse(t *testing.T, response *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		t.Fatalf("decode response: %v", err)
	}
}

func assertErrorCode(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var got errorResponse
	decodeResponse(t, response, &got)
	if got.Error.Code != want || got.Error.Message == "" {
		t.Fatalf("error = %#v, want code %q", got.Error, want)
	}
}

func TestCloseUnconsumedResponseWriterImplicitWriteCommitsHeaderAndClosesWhenUnconsumed(t *testing.T) {
	t.Run("unconsumed_body_sets_connection_close_and_expires_read_deadline_once", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, startPath, strings.NewReader(`{"operationId":"op-1"}`))
		recorder := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		wrapped := &closeUnconsumedResponseWriter{
			ResponseWriter: recorder,
			body:           trackRequestBody(req),
		}
		before := time.Now()
		n, err := wrapped.Write([]byte("first-"))
		after := time.Now()
		if err != nil || n != len("first-") {
			t.Fatalf("first Write = (%d, %v), want (%d, nil)", n, err, len("first-"))
		}
		if !wrapped.wroteHeader {
			t.Fatal("expected wroteHeader=true after implicit 200 Write")
		}
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", recorder.Code)
		}
		if got := recorder.Header().Get("Connection"); got != "close" {
			t.Fatalf("Connection = %q, want close", got)
		}
		if len(recorder.readDeadlines) != 1 || recorder.readDeadlines[0].IsZero() ||
			recorder.readDeadlines[0].Before(before) || recorder.readDeadlines[0].After(after) {
			t.Fatalf("readDeadlines = %v, want 1 immediate deadline in [%v, %v]", recorder.readDeadlines, before, after)
		}
		if _, err := wrapped.Write([]byte("second")); err != nil {
			t.Fatalf("second Write error = %v", err)
		}
		if len(recorder.readDeadlines) != 1 {
			t.Fatalf("readDeadlines after second Write = %v, want 1", recorder.readDeadlines)
		}
		if got := recorder.Body.String(); got != "first-second" {
			t.Fatalf("body = %q, want first-second", got)
		}
	})

	t.Run("consumed_body_commits_200_without_connection_close_or_expired_deadline", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, startPath, strings.NewReader(`{}`))
		recorder := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		wrapped := &closeUnconsumedResponseWriter{
			ResponseWriter: recorder,
			body:           trackRequestBody(req),
		}
		if _, err := io.ReadAll(req.Body); err != nil {
			t.Fatalf("ReadAll(req.Body): %v", err)
		}
		if _, err := wrapped.Write([]byte("ok")); err != nil {
			t.Fatalf("Write error = %v", err)
		}
		if !wrapped.wroteHeader || recorder.Code != http.StatusOK {
			t.Fatalf("wroteHeader=%t status=%d, want true and 200", wrapped.wroteHeader, recorder.Code)
		}
		if got := recorder.Header().Get("Connection"); got != "" {
			t.Fatalf("Connection = %q, want empty", got)
		}
		if len(recorder.readDeadlines) != 0 {
			t.Fatalf("readDeadlines = %v, want none", recorder.readDeadlines)
		}
	})
}

type staticStatusObserver struct {
	state readiness.State
}

func (s staticStatusObserver) Observe(context.Context) readiness.State { return s.state }

type staticArtifactObserver struct {
	obs *artifact.Observation
}

func (s staticArtifactObserver) Observation() *artifact.Observation { return s.obs }

type staticActivationOverride struct {
	gen    uint64
	active bool
	prior  *artifact.Observation
}

func (s staticActivationOverride) ActivationStatusOverride() (uint64, bool, *artifact.Observation) {
	return s.gen, s.active, s.prior
}

func TestStatusMasksInFlightActivationWithStartingAndPriorArtifact(t *testing.T) {
	idPrior := artifact.ID("sha256:" + strings.Repeat("a", 64))
	idCandidate := artifact.ID("sha256:" + strings.Repeat("b", 64))
	priorObs := &artifact.Observation{
		Engine:     artifact.EngineCPA,
		Version:    "8.0.55",
		ArtifactID: idPrior,
	}
	candidateObs := &artifact.Observation{
		Engine:     artifact.EngineCPA,
		Version:    "8.1.0",
		ArtifactID: idCandidate,
	}

	t.Run("masks_offline_and_candidate_artifact", func(t *testing.T) {
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status:            staticStatusObserver{state: readiness.Offline},
			Artifact:          staticArtifactObserver{obs: candidateObs},
			ActivationStatus:  staticActivationOverride{active: true, prior: priorObs},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, statusPath, nil)
		req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
		req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.Code, resp.Body.String())
		}
		var got statusResponse
		decodeResponse(t, resp, &got)
		if got.State != string(readiness.Starting) {
			t.Fatalf("state = %q, want starting", got.State)
		}
		if got.CPAObservedVersion != "8.0.55" || got.ActiveGatewayArtifact == nil || got.ActiveGatewayArtifact.ArtifactID != idPrior {
			t.Fatalf("masked artifact = (%q, %+v), want prior %q", got.CPAObservedVersion, got.ActiveGatewayArtifact, idPrior)
		}
	})

	t.Run("masks_nil_prior_without_leaking_candidate", func(t *testing.T) {
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status:            staticStatusObserver{state: readiness.Offline},
			Artifact:          staticArtifactObserver{obs: candidateObs},
			ActivationStatus:  staticActivationOverride{active: true, prior: nil},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, statusPath, nil)
		req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
		req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		var got statusResponse
		decodeResponse(t, resp, &got)
		if got.State != string(readiness.Starting) || got.ActiveGatewayArtifact != nil || got.CPAObservedVersion != "" {
			t.Fatalf("got = %+v, want starting with nil artifact", got)
		}
	})
}

type hookStatusObserver struct {
	observe func(context.Context) readiness.State
}

func (h hookStatusObserver) Observe(ctx context.Context) readiness.State {
	return h.observe(ctx)
}

type mutableArtifactObserver struct {
	mu  sync.Mutex
	obs *artifact.Observation
}

func (m *mutableArtifactObserver) Observation() *artifact.Observation {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.obs == nil {
		return nil
	}
	copied := *m.obs
	return &copied
}

func (m *mutableArtifactObserver) set(obs *artifact.Observation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.obs = obs
}

type mutableActivationOverride struct {
	mu     sync.Mutex
	gen    uint64
	active bool
	prior  *artifact.Observation
	onRead func(m *mutableActivationOverride)
}

func (m *mutableActivationOverride) ActivationStatusOverride() (uint64, bool, *artifact.Observation) {
	m.mu.Lock()
	onRead := m.onRead
	m.mu.Unlock()
	if onRead != nil {
		onRead(m)
	}
	m.mu.Lock()
	gen, active, prior := m.gen, m.active, m.prior
	m.mu.Unlock()
	if !active || prior == nil {
		return gen, active, nil
	}
	copied := *prior
	return gen, active, &copied
}

func TestStatusDetectsMidReadActivationABATransition(t *testing.T) {
	idPrior := artifact.ID("sha256:" + strings.Repeat("a", 64))
	idCandidate := artifact.ID("sha256:" + strings.Repeat("b", 64))
	priorObs := &artifact.Observation{
		Engine:     artifact.EngineCPA,
		Version:    "8.0.55",
		ArtifactID: idPrior,
	}
	candidateObs := &artifact.Observation{
		Engine:     artifact.EngineCPA,
		Version:    "8.1.0",
		ArtifactID: idCandidate,
	}

	t.Run("rollback_aba_discards_stale_offline_and_uncommitted_candidate", func(t *testing.T) {
		art := &mutableArtifactObserver{obs: priorObs}
		override := &mutableActivationOverride{gen: 4, active: false}
		var observeCalls atomic.Int32
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status: hookStatusObserver{observe: func(context.Context) readiness.State {
				if observeCalls.Add(1) == 1 {
					// Simulate an activation starting and rolling back completely while
					// serveStatus is between gen1 and gen2: intermediate read sees
					// Offline and candidate B, then gen advances to 6 (inactive, A).
					art.set(candidateObs)
					override.mu.Lock()
					override.gen = 5
					override.active = true
					override.prior = priorObs
					override.mu.Unlock()
					go_like := func() {
						art.set(priorObs)
						override.mu.Lock()
						override.gen = 6
						override.active = false
						override.prior = nil
						override.mu.Unlock()
					}
					// Return intermediate Offline+B first? Wait: if art is restored before
					// serveStatus reads art.Observation(), serveStatus still reads Offline
					// from Status.Observe AND gen advances to 6. Even worse: if art is
					// restored right AFTER serveStatus reads art.Observation(), serveStatus
					// captured (Offline, B) in attempt 0! Let's capture (Offline, B) first
					// and restore A when gen2 is read!
					override.mu.Lock()
					override.onRead = func(m *mutableActivationOverride) {
						m.mu.Lock()
						m.onRead = nil
						m.mu.Unlock()
						go_like()
					}
					override.mu.Unlock()
					return readiness.Offline
				}
				return readiness.Ready
			}},
			Artifact:         art,
			ActivationStatus: override,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, statusPath, nil)
		req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
		req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.Code, resp.Body.String())
		}
		var got statusResponse
		decodeResponse(t, resp, &got)
		if got.State != string(readiness.Ready) {
			t.Fatalf("state = %q, want ready (must discard stale offline from ABA)", got.State)
		}
		if got.CPAObservedVersion != "8.0.55" || got.ActiveGatewayArtifact == nil || got.ActiveGatewayArtifact.ArtifactID != idPrior {
			t.Fatalf("artifact = (%q, %+v), want restored prior %q", got.CPAObservedVersion, got.ActiveGatewayArtifact, idPrior)
		}
		if observeCalls.Load() != 2 {
			t.Fatalf("observeCalls = %d, want 2 (initial + 1 retry)", observeCalls.Load())
		}
	})

	t.Run("commit_aba_discards_stale_offline_and_observes_committed_candidate", func(t *testing.T) {
		art := &mutableArtifactObserver{obs: priorObs}
		override := &mutableActivationOverride{gen: 10, active: false}
		var observeCalls atomic.Int32
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status: hookStatusObserver{observe: func(context.Context) readiness.State {
				if observeCalls.Add(1) == 1 {
					// Simulate activation starting and committing B mid-read: attempt 0
					// observes Offline + prior A, while gen moves 10 -> 11 -> 12.
					override.mu.Lock()
					override.onRead = func(m *mutableActivationOverride) {
						m.mu.Lock()
						m.onRead = nil
						m.gen = 12
						m.active = false
						m.prior = nil
						m.mu.Unlock()
						art.set(candidateObs)
					}
					override.mu.Unlock()
					return readiness.Offline
				}
				return readiness.Ready
			}},
			Artifact:         art,
			ActivationStatus: override,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, statusPath, nil)
		req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
		req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		var got statusResponse
		decodeResponse(t, resp, &got)
		if got.State != string(readiness.Ready) {
			t.Fatalf("state = %q, want ready (must not leak transient offline)", got.State)
		}
		if got.CPAObservedVersion != "8.1.0" || got.ActiveGatewayArtifact == nil || got.ActiveGatewayArtifact.ArtifactID != idCandidate {
			t.Fatalf("artifact = (%q, %+v), want committed candidate %q", got.CPAObservedVersion, got.ActiveGatewayArtifact, idCandidate)
		}
		if observeCalls.Load() != 2 {
			t.Fatalf("observeCalls = %d, want 2", observeCalls.Load())
		}
	})

	t.Run("bounded_retry_fallback_when_activation_gen_keeps_advancing", func(t *testing.T) {
		art := &mutableArtifactObserver{obs: candidateObs}
		override := &mutableActivationOverride{
			gen:    1,
			active: false,
			onRead: func(m *mutableActivationOverride) {
				m.mu.Lock()
				m.gen++
				m.mu.Unlock()
			},
		}
		var observeCalls atomic.Int32
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status: hookStatusObserver{observe: func(context.Context) readiness.State {
				observeCalls.Add(1)
				return readiness.Offline
			}},
			Artifact:         art,
			ActivationStatus: override,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, statusPath, nil)
		req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
		req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		var got statusResponse
		decodeResponse(t, resp, &got)
		if got.State != string(readiness.Unknown) || got.ActiveGatewayArtifact != nil || got.CPAObservedVersion != "" {
			t.Fatalf("bounded fallback = %+v, want unknown with cleared artifact", got)
		}
		if observeCalls.Load() != maxActivationStatusRetries+1 {
			t.Fatalf("observeCalls = %d, want %d", observeCalls.Load(), maxActivationStatusRetries+1)
		}
	})

	t.Run("concurrent_commit_and_rollback_interleavings_never_leak_offline_or_uncommitted_candidate", func(t *testing.T) {
		var stateMu sync.Mutex
		procState := readiness.Ready
		art := &mutableArtifactObserver{obs: priorObs}
		override := &mutableActivationOverride{gen: 1, active: false}
		h, err := NewHandler(Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             testRuntimeToken,
			Status: hookStatusObserver{observe: func(context.Context) readiness.State {
				stateMu.Lock()
				defer stateMu.Unlock()
				return procState
			}},
			Artifact:         art,
			ActivationStatus: override,
		})
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var writerWG sync.WaitGroup
		writerWG.Add(1)
		go func() {
			defer writerWG.Done()
			for range 40 {
				// Rollback cycle: mask with prior A, drop to Offline + B, restore A, unmask.
				override.mu.Lock()
				override.gen++
				override.active = true
				override.prior = priorObs
				override.mu.Unlock()

				stateMu.Lock()
				procState = readiness.Offline
				stateMu.Unlock()
				art.set(candidateObs)

				art.set(priorObs)
				stateMu.Lock()
				procState = readiness.Ready
				stateMu.Unlock()

				override.mu.Lock()
				override.active = false
				override.prior = nil
				override.gen++
				override.mu.Unlock()

				// Commit cycle: mask with prior A, drop to Offline + B, Ready, unmask with B committed.
				override.mu.Lock()
				override.gen++
				override.active = true
				override.prior = priorObs
				override.mu.Unlock()

				stateMu.Lock()
				procState = readiness.Offline
				stateMu.Unlock()
				art.set(candidateObs)

				stateMu.Lock()
				procState = readiness.Ready
				stateMu.Unlock()
				override.mu.Lock()
				override.active = false
				override.prior = nil
				override.gen++
				override.mu.Unlock()

				// Reset back to A for next iteration.
				art.set(priorObs)
			}
			cancel()
		}()

		var readersWG sync.WaitGroup
		for range 4 {
			readersWG.Add(1)
			go func() {
				defer readersWG.Done()
				for ctx.Err() == nil {
					req := httptest.NewRequest(http.MethodGet, statusPath, nil)
					req.Header.Set("Authorization", "Bearer "+testRuntimeToken)
					req.Header.Set(ArtifactObservationHeader, ArtifactObservationFeature)
					resp := httptest.NewRecorder()
					h.ServeHTTP(resp, req)
					var got statusResponse
					if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
						t.Errorf("decode status: %v", err)
						return
					}
					if got.State == string(readiness.Offline) {
						t.Errorf("observed leaked transient offline state during concurrent activation: %+v", got)
						return
					}
					if got.State == string(readiness.Starting) && got.ActiveGatewayArtifact != nil && got.ActiveGatewayArtifact.ArtifactID == idCandidate {
						t.Errorf("observed uncommitted candidate B while masked starting: %+v", got)
						return
					}
				}
			}()
		}
		writerWG.Wait()
		readersWG.Wait()
	})
}
