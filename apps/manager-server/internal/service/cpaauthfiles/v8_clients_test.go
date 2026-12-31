package cpaauthfiles

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// v8OnlyCredentialsServer serves only /v8/management/credentials* and answers
// 404 for every /v0/management route, matching a CPA with the legacy routes
// removed. It records every request path so tests can prove no v0 call is made.
type v8OnlyCredentialsServer struct {
	server *httptest.Server
	mu     sync.Mutex
	paths  []string
}

func newV8OnlyCredentialsServer(t *testing.T) *v8OnlyCredentialsServer {
	t.Helper()
	s := &v8OnlyCredentialsServer{}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *v8OnlyCredentialsServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.paths = append(s.paths, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/v0/management/") {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer mgmt" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/v8/management/credentials":
		switch r.Method {
		case http.MethodGet:
			// Extra v8 credential metadata fields the client must tolerate.
			_, _ = io.WriteString(w, `{"observed_at":"2026-12-17T00:00:00Z","files":[{
				"id":"runtime-codex","name":"codex-auth.json","auth_index":"7","provider":"codex",
				"account":"alice@example.com","account_id":"acct-1","disabled":false,
				"siwc_bind_supported":true,"use_siwc":false,"siwc_status":"off","siwc_bound":false,
				"requires_sign_in":false,"renewal_state":"renewal_verified","recovery_stage":"inference_verified",
				"adopted":true,"inference_verified":true,"renewal_verified":true,"next_action":null
			}]}`)
		case http.MethodDelete:
			if r.URL.Query().Get("name") != "codex-auth.json" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	case "/v8/management/credentials/status":
		if r.Method != http.MethodPatch {
			http.NotFound(w, r)
			return
		}
		var payload struct {
			Name      string `json:"name"`
			AuthIndex string `json:"auth_index"`
			Disabled  *bool  `json:"disabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if payload.Name != "runtime-codex" || payload.AuthIndex != "7" || payload.Disabled == nil || !*payload.Disabled {
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok","disabled":true}`)
	case "/v8/management/credentials/download":
		if r.URL.Query().Get("name") != "codex-auth.json" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"codex","email":"alice@example.com"}`)
	default:
		http.NotFound(w, r)
	}
}

func (s *v8OnlyCredentialsServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.paths))
	copy(out, s.paths)
	return out
}

func TestV8OnlyCredentialsClientListStatusDownloadDeleteNeverTouchV0(t *testing.T) {
	srv := newV8OnlyCredentialsServer(t)
	client := New(srv.server.Client())
	ctx := context.Background()

	files, err := client.Fetch(ctx, srv.server.URL, "mgmt")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(files) != 1 || files[0].ID != "runtime-codex" || files[0].Name != "codex-auth.json" || files[0].AuthIndex != "7" || files[0].Provider != "codex" {
		t.Fatalf("Fetch() files = %#v", files)
	}
	if files[0].Disabled || files[0].RuntimeOnly {
		t.Fatalf("Fetch() flags = %#v", files[0])
	}

	strict, err := client.FetchStrictInventory(ctx, srv.server.URL, "mgmt")
	if err != nil || len(strict) != 1 || strict[0].ID != "runtime-codex" {
		t.Fatalf("FetchStrictInventory() = (%#v, %v)", strict, err)
	}

	present, err := client.PhysicalFileExists(ctx, srv.server.URL, "mgmt", "codex-auth.json")
	if err != nil || !present {
		t.Fatalf("PhysicalFileExists() = (%t, %v), want (true, nil)", present, err)
	}

	body, err := client.Download(ctx, srv.server.URL, "mgmt", "codex-auth.json")
	if err != nil || !strings.Contains(string(body), `"type":"codex"`) {
		t.Fatalf("Download() = (%q, %v)", string(body), err)
	}

	if err := client.PatchDisabled(ctx, srv.server.URL, "mgmt", "codex-auth.json", true, "7"); err != nil {
		t.Fatalf("PatchDisabled() error = %v", err)
	}

	if err := client.Delete(ctx, srv.server.URL, "mgmt", "codex-auth.json"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	for _, path := range srv.requests() {
		if strings.Contains(path, "/v0/management") {
			t.Fatalf("v0 management path requested: %q", path)
		}
	}
}

func TestCredentialsFallbackToLegacyOnlyOn404Or405(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				if strings.HasPrefix(r.URL.Path, "/v8/management/") {
					w.WriteHeader(status)
					return
				}
				switch r.URL.Path {
				case "/v0/management/auth-files":
					switch r.Method {
					case http.MethodGet:
						_, _ = io.WriteString(w, `{"files":[{"id":"runtime-codex","name":"codex-auth.json","auth_index":"7","provider":"codex"}]}`)
					case http.MethodDelete:
						_, _ = io.WriteString(w, `{"status":"ok"}`)
					default:
						http.NotFound(w, r)
					}
				case "/v0/management/auth-files/status":
					_, _ = io.WriteString(w, `{"status":"ok"}`)
				case "/v0/management/auth-files/download":
					_, _ = io.WriteString(w, `{"type":"codex"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			client := New(server.Client())
			files, err := client.Fetch(context.Background(), server.URL, "mgmt")
			if err != nil || len(files) != 1 {
				t.Fatalf("Fetch() = (%#v, %v)", files, err)
			}
			if err := client.PatchDisabled(context.Background(), server.URL, "mgmt", "codex-auth.json", true, "7"); err != nil {
				t.Fatalf("PatchDisabled() error = %v", err)
			}
			if err := client.Delete(context.Background(), server.URL, "mgmt", "codex-auth.json"); err != nil {
				t.Fatalf("Delete() error = %v", err)
			}
			want := []string{
				"GET /v8/management/credentials",
				"GET /v0/management/auth-files",
				"GET /v8/management/credentials",
				"GET /v0/management/auth-files",
				"PATCH /v8/management/credentials/status",
				"PATCH /v0/management/auth-files/status",
				"DELETE /v8/management/credentials",
				"DELETE /v0/management/auth-files",
			}
			if strings.Join(paths, ",") != strings.Join(want, ",") {
				t.Fatalf("paths = %v, want %v", paths, want)
			}
		})
	}
}

func TestCredentialsAuthRefusalDoesNotFallBackToLegacy(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	if _, err := New(server.Client()).Fetch(context.Background(), server.URL, "mgmt"); err == nil {
		t.Fatal("Fetch() error = nil, want unauthorized error")
	}
	want := []string{"GET /v8/management/credentials"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestV8ResourceNotFoundNeverFallsBackToV0(t *testing.T) {
	for _, withVersionHeader := range []bool{true, false} {
		name := "without_version_header"
		if withVersionHeader {
			name = "with_v8_version_header"
		}
		t.Run(name, func(t *testing.T) {
			var v0Hits int
			var v8Paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/v0/management/") {
					v0Hits++
					http.NotFound(w, r)
					return
				}
				v8Paths = append(v8Paths, r.Method+" "+r.URL.Path)
				if withVersionHeader {
					w.Header().Set("X-CPA-Version", "v8.1.29")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				switch r.URL.Path {
				case "/v8/management/credentials/download":
					_, _ = io.WriteString(w, `{"error":"file not found"}`)
				case "/v8/management/credentials/status":
					_, _ = io.WriteString(w, `{"error":"auth file not found"}`)
				case "/v8/management/credentials":
					if r.Method == http.MethodDelete {
						_, _ = io.WriteString(w, `{"error":"file not found"}`)
						return
					}
					http.NotFound(w, r)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			client := New(server.Client())
			ctx := context.Background()

			exists, err := client.PhysicalFileExists(ctx, server.URL, "mgmt", "missing.json")
			if err != nil || exists {
				t.Fatalf("PhysicalFileExists() = (%t, %v), want (false, nil)", exists, err)
			}

			_, err = client.Download(ctx, server.URL, "mgmt", "missing.json")
			if !errors.Is(err, ErrAuthFileNotFound) || !strings.Contains(err.Error(), "file not found") {
				t.Fatalf("Download() err = %v, want ErrAuthFileNotFound with preserved JSON body", err)
			}

			err = client.PatchDisabledTarget(ctx, server.URL, "mgmt", StatusMutationTarget{
				Scope:    StatusMutationScopeCredential,
				Selector: "runtime-missing",
				File:     File{ID: "runtime-missing", Name: "missing.json", AuthIndex: "7"},
			}, true)
			var statusErr *actionHTTPError
			if !errors.As(err, &statusErr) || statusErr.statusCode != http.StatusNotFound || !strings.Contains(statusErr.body, "auth file not found") {
				t.Fatalf("PatchDisabledTarget() err = %v, want 404 actionHTTPError with preserved JSON body", err)
			}

			err = client.Delete(ctx, server.URL, "mgmt", "missing.json")
			statusErr = nil
			if !errors.As(err, &statusErr) || statusErr.statusCode != http.StatusNotFound || !strings.Contains(statusErr.body, "file not found") {
				t.Fatalf("Delete() err = %v, want 404 actionHTTPError with preserved JSON body", err)
			}

			if v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", v0Hits)
			}
			want := []string{
				"GET /v8/management/credentials/download",
				"GET /v8/management/credentials/download",
				"PATCH /v8/management/credentials/status",
				"DELETE /v8/management/credentials",
			}
			if strings.Join(v8Paths, ",") != strings.Join(want, ",") {
				t.Fatalf("v8Paths = %v, want %v", v8Paths, want)
			}
		})
	}
}

func TestPhysicalFileExistsAmbiguousProxyJSON404IsNotReportedAbsent(t *testing.T) {
	t.Run("proxy route error on both routes stays inconclusive", func(t *testing.T) {
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.Method+" "+r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"route not found"}`)
		}))
		t.Cleanup(server.Close)

		present, err := New(server.Client()).PhysicalFileExists(context.Background(), server.URL, "mgmt", "missing.json")
		if err == nil {
			t.Fatalf("PhysicalFileExists() = (%t, nil), want error for ambiguous proxy route 404", present)
		}
		if present {
			t.Fatal("PhysicalFileExists() present = true, want false on error")
		}
		want := []string{
			"GET /v8/management/credentials/download",
			"GET /v0/management/auth-files/download",
		}
		if strings.Join(paths, ",") != strings.Join(want, ",") {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
	})

	t.Run("legacy route resolves ambiguous v8 JSON 404", func(t *testing.T) {
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.Method+" "+r.URL.Path)
			if r.URL.Path == "/v0/management/auth-files/download" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"type":"codex"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"route not found"}`)
		}))
		t.Cleanup(server.Close)

		present, err := New(server.Client()).PhysicalFileExists(context.Background(), server.URL, "mgmt", "codex-auth.json")
		if err != nil || !present {
			t.Fatalf("PhysicalFileExists() = (%t, %v), want (true, nil)", present, err)
		}
		want := []string{
			"GET /v8/management/credentials/download",
			"GET /v0/management/auth-files/download",
		}
		if strings.Join(paths, ",") != strings.Join(want, ",") {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
	})
}

func TestPhysicalFileExistsResourceNotFoundStillAbsentWithoutLegacyFallback(t *testing.T) {
	for _, tc := range []struct {
		name        string
		version     string
		errorString string
	}{
		{name: "file not found without version header", errorString: "file not found"},
		{name: "auth file not found without version header", errorString: "auth file not found"},
		{name: "credential not found without version header", errorString: "credential not found"},
		{name: "not_found without version header", errorString: "not_found"},
		{name: "file not found with v8 header", version: "v8.1.29", errorString: "file not found"},
		{name: "auth file not found with v8 header", version: "v8.1.29", errorString: "auth file not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v0Hits int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/v0/management/") {
					v0Hits++
					http.NotFound(w, r)
					return
				}
				if tc.version != "" {
					w.Header().Set("X-CPA-Version", tc.version)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"`+tc.errorString+`"}`)
			}))
			t.Cleanup(server.Close)

			present, err := New(server.Client()).PhysicalFileExists(context.Background(), server.URL, "mgmt", "missing.json")
			if err != nil || present {
				t.Fatalf("PhysicalFileExists() = (%t, %v), want (false, nil)", present, err)
			}
			if v0Hits != 0 {
				t.Fatalf("v0Hits = %d, want 0", v0Hits)
			}
		})
	}
}

func TestAmbiguousJSON404NeverRetriesMutationsOrDownload(t *testing.T) {
	var v0Hits int
	var v8Paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v0/management/") {
			v0Hits++
			http.NotFound(w, r)
			return
		}
		v8Paths = append(v8Paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"route not found"}`)
	}))
	t.Cleanup(server.Close)
	client := New(server.Client())
	ctx := context.Background()

	if _, err := client.Download(ctx, server.URL, "mgmt", "missing.json"); !errors.Is(err, ErrAuthFileNotFound) {
		t.Fatalf("Download() err = %v, want ErrAuthFileNotFound without legacy retry", err)
	}
	err := client.PatchDisabledTarget(ctx, server.URL, "mgmt", StatusMutationTarget{
		Scope:    StatusMutationScopeCredential,
		Selector: "runtime-missing",
		File:     File{ID: "runtime-missing", Name: "missing.json", AuthIndex: "7"},
	}, true)
	var statusErr *actionHTTPError
	if !errors.As(err, &statusErr) || statusErr.statusCode != http.StatusNotFound {
		t.Fatalf("PatchDisabledTarget() err = %v, want 404 actionHTTPError without legacy retry", err)
	}
	if err := client.Delete(ctx, server.URL, "mgmt", "missing.json"); !errors.As(err, &statusErr) || statusErr.statusCode != http.StatusNotFound {
		t.Fatalf("Delete() err = %v, want 404 actionHTTPError without legacy retry", err)
	}
	if v0Hits != 0 {
		t.Fatalf("v0Hits = %d, want 0", v0Hits)
	}
	want := []string{
		"GET /v8/management/credentials/download",
		"PATCH /v8/management/credentials/status",
		"DELETE /v8/management/credentials",
	}
	if strings.Join(v8Paths, ",") != strings.Join(want, ",") {
		t.Fatalf("v8Paths = %v, want %v", v8Paths, want)
	}
}
