package cpa

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestExternalProbeIgnoresTheEnvironmentProxy proves the version probe reaches
// the CPA directly. It judges the hop a write would take, so an installed
// HTTP_PROXY must not become the hop that answers for the user's CPA — the
// credential it carries is the user's management key.
func TestExternalProbeIgnoresTheEnvironmentProxy(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("https_proxy", proxy.URL)

	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-CPA-Version", "v8.0.13")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer cpa.Close()

	report, err := ObserveExternalVersion(t.Context(), cpa.URL, "management-key")
	if err != nil {
		t.Fatalf("probe through a direct transport: %v", err)
	}
	if report.Support != VersionSupportSupported {
		t.Fatalf("report = %+v", report)
	}
	if proxied.Load() != 0 {
		t.Fatalf("the probe travelled through the environment proxy %d times", proxied.Load())
	}
}

// TestExternalProbeDoesNotFollowARedirect proves a redirect is an answer this
// Manager refuses to chase: following it would authenticate the management
// credential against a host the committed address never named.
func TestExternalProbeDoesNotFollowARedirect(t *testing.T) {
	var followed atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Add(1)
		w.Header().Set("X-CPA-Version", "v8.0.13")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer elsewhere.Close()

	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer cpa.Close()

	report, err := ObserveExternalVersion(t.Context(), cpa.URL, "management-key")
	if !errors.Is(err, ErrProofUnavailable) {
		t.Fatalf("probe on a redirect = %v, want ErrProofUnavailable", err)
	}
	if report != (ExternalVersionReport{}) {
		t.Fatalf("report on a redirect = %+v", report)
	}
	if followed.Load() != 0 {
		t.Fatalf("the probe followed the redirect %d times", followed.Load())
	}
}

// TestExternalProbeBoundsItsBudget proves the probe cannot hold a write open:
// every External write runs it while a save holds the Manager's lock, so its
// budget is the same five seconds the write transport allows.
func TestExternalProbeBoundsItsBudget(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
		}
	}))
	defer slow.Close()

	started := time.Now()
	_, err := ObserveExternalVersion(t.Context(), slow.URL, "management-key")
	if !errors.Is(err, ErrProofUnavailable) {
		t.Fatalf("probe on a silent CPA = %v, want ErrProofUnavailable", err)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("the probe held its caller for %s", elapsed)
	}
}

// TestExternalProbeTreatsAForbiddenAnswerAsARejection is the ban case: CPA v8
// answers 403 while an address is banned for too many failed authentications,
// and 401 to a credential it does not hold. Both are the CPA refusing this
// Manager, so neither may be reported as an unavailable version proof or as a
// version class.
func TestExternalProbeTreatsAForbiddenAnswerAsARejection(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer server.Close()
			report, err := ObserveExternalVersion(t.Context(), server.URL, "management-key")
			if !errors.Is(err, ErrManagementRejected) {
				t.Fatalf("probe = %v, want ErrManagementRejected", err)
			}
			if errors.Is(err, ErrProofUnavailable) {
				t.Fatal("a refusal was reported as an unavailable proof")
			}
			if report != (ExternalVersionReport{}) {
				t.Fatalf("report = %+v", report)
			}
		})
	}
}

// TestExternalUsageStatisticsTreatsAForbiddenAnswerAsARejection proves the
// statistics read and write both report a 403 as the same rejection the probe
// and the rebind verification do: one code for a CPA that refuses this Manager,
// whichever exchange met it.
func TestExternalUsageStatisticsTreatsAForbiddenAnswerAsARejection(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case externalUsageStatisticsPath, "/v8/management/config":
				default:
					t.Fatalf("authenticated read path = %q", r.URL.Path)
				}
				w.WriteHeader(status)
			}))
			defer server.Close()

			enabled, err := FetchExternalUsageStatistics(t.Context(), server.URL, "management-key")
			if !errors.Is(err, ErrManagementRejected) || enabled {
				t.Fatalf("fetch = %v %v, want the typed rejection", enabled, err)
			}
			if err = SetExternalUsageStatistics(t.Context(), server.URL, "management-key", true); !errors.Is(err, ErrManagementRejected) {
				t.Fatalf("write = %v, want the typed rejection", err)
			}
			// The probe over the same CPA reports the same typed blocker.
			if _, err = ObserveExternalVersion(t.Context(), server.URL, "management-key"); !errors.Is(err, ErrManagementRejected) {
				t.Fatalf("probe = %v, want the typed rejection", err)
			}
		})
	}
}

// TestExternalProbeSharesOneFiveSecondBudgetAcrossV8ToV0Fallback proves that
// a v8 404 fallback to v0 shares ONE single deadline budget rather than
// restarting a fresh timeout on the second request.
func TestExternalProbeSharesOneFiveSecondBudgetAcrossV8ToV0Fallback(t *testing.T) {
	t.Run("shorter caller deadline bounds v8 then v0 sequence", func(t *testing.T) {
		var v0CompletedOK atomic.Bool
		var v0SawCtxCanceled atomic.Bool
		v0Done := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v8/management/config":
				time.Sleep(90 * time.Millisecond)
				http.NotFound(w, r)
			case "/v0/management/config":
				defer close(v0Done)
				select {
				case <-time.After(80 * time.Millisecond):
					v0CompletedOK.Store(true)
					w.Header().Set("X-CPA-Version", "v7.2.130")
					_, _ = w.Write([]byte(`{"usage-statistics-enabled":false}`))
				case <-r.Context().Done():
					v0SawCtxCanceled.Store(true)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		started := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
		defer cancel()
		_, err := ObserveExternalVersion(ctx, server.URL, "management-key")
		elapsed := time.Since(started)
		if !errors.Is(err, ErrProofUnavailable) {
			t.Fatalf("ObserveExternalVersion() error = %v, want ErrProofUnavailable", err)
		}
		if elapsed >= 165*time.Millisecond {
			t.Fatalf("ObserveExternalVersion() elapsed = %s, want shared 120ms deadline rather than two sequential timeouts", elapsed)
		}
		select {
		case <-v0Done:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("v0 handler did not finish after client cancellation")
		}
		if v0CompletedOK.Load() || !v0SawCtxCanceled.Load() {
			t.Fatalf("v0CompletedOK=%v v0SawCtxCanceled=%v, want false and true", v0CompletedOK.Load(), v0SawCtxCanceled.Load())
		}
	})

	t.Run("transport probe budget is shared without shorter caller deadline", func(t *testing.T) {
		var v0Hits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v8/management/config":
				time.Sleep(90 * time.Millisecond)
				http.NotFound(w, r)
			case "/v0/management/config":
				v0Hits.Add(1)
				select {
				case <-time.After(80 * time.Millisecond):
					w.Header().Set("X-CPA-Version", "v7.2.130")
					_, _ = w.Write([]byte(`{"usage-statistics-enabled":false}`))
				case <-r.Context().Done():
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		tr := &Transport{client: &http.Client{Timeout: 120 * time.Millisecond}, endpoint: server.URL}
		_, _, err := tr.ObserveVersionAndUsage(t.Context(), "management-key")
		if !errors.Is(err, ErrProofUnavailable) {
			t.Fatalf("ObserveVersionAndUsage() error = %v, want ErrProofUnavailable", err)
		}
		if v0Hits.Load() != 1 {
			t.Fatalf("v0Hits = %d, want 1 attempt canceled mid-flight under shared budget", v0Hits.Load())
		}
	})
}
