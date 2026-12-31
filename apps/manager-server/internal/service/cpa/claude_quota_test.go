package cpa

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const healthyClaudeQuota = `{"five_hour":{"utilization":0},"seven_day":{"utilization":99.5}}`

func TestVerifyClaudeSharedQuota(t *testing.T) {
	tests := []struct {
		name string
		body string
		status int
		want bool
	}{
		{"healthy string body", healthyClaudeQuota, 200, true},
		{"missing", `{"five_hour":{"utilization":3}}`, 200, false},
		{"exhausted", `{"five_hour":{"utilization":100},"seven_day":{"utilization":3}}`, 200, false},
		{"negative", `{"five_hour":{"utilization":-1},"seven_day":{"utilization":3}}`, 200, false},
		{"nonfinite", `{"five_hour":{"utilization":"NaN"},"seven_day":{"utilization":3}}`, 200, false},
		{"malformed", `{"five_hour":`, 200, false},
		{"duplicate key", `{"five_hour":{"utilization":100,"utilization":1},"seven_day":{"utilization":3}}`, 200, false},
		{"upstream error", healthyClaudeQuota, 429, false},
		{"limits", `{"limits":[{"kind":"session","group":"session","percent":"18","is_active":true},{"kind":"weekly_all","group":"weekly","scope":null,"utilization":23}]}`, 200, true},
		{"scoped only", `{"limits":[{"kind":"session","percent":1},{"kind":"weekly","percent":2,"scope":{"model":"x"}}]}`, 200, false},
		{"duplicate limits", `{"limits":[{"kind":"session","percent":1},{"kind":"weekly","percent":2},{"kind":"weekly_all","percent":3}]}`, 200, false},
		{"mixed duplicate", `{"five_hour":{"utilization":1},"limits":[{"kind":"session","percent":1},{"kind":"weekly","percent":3}]}`, 200, false},
		{"inactive", `{"limits":[{"kind":"session","percent":1,"is_active":false},{"kind":"weekly","percent":2}]}`, 200, false},
		{"ambiguous percent", `{"limits":[{"kind":"session","percent":1,"utilization":2},{"kind":"weekly","percent":2}]}`, 200, false},
		{"ambiguous group", `{"five_hour":{"utilization":1},"seven_day":{"utilization":2},"limits":[{"kind":"session","group":"weekly","percent":100}]}`, 200, false},
		{"ambiguous native", `{"five_hour":{"utilization":1,"percent":100},"seven_day":{"utilization":2}}`, 200, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v8/management/requests/api-call" || r.Header.Get("Authorization") != "Bearer management-key" {
					t.Errorf("unexpected management request: %s %s", r.Method, r.URL.Path)
				}
				var request struct {
					AuthIndex string `json:"authIndex"`
					Method string `json:"method"`
					URL string `json:"url"`
					Header map[string]string `json:"header"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				if request.AuthIndex != " exact-index " || request.Method != "GET" || request.URL != "https://api.anthropic.com/api/oauth/usage" || request.Header["Authorization"] != "Bearer $TOKEN$" || request.Header["anthropic-beta"] != "oauth-2025-04-20" {
					t.Errorf("unexpected fixed request: %+v", request)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code":tc.status, "body":tc.body})
			}))
			defer s.Close()
			got, err := VerifyClaudeSharedQuota(context.Background(), s.URL, "management-key", " exact-index ")
			if err != nil || got != tc.want {
				t.Fatalf("got (%v, %v), want (%v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestVerifyClaudeSharedQuotaManagementResponses(t *testing.T) {
	tests := []struct {
		name string
		status int
		response string
		fallback bool
		want bool
		wantErr bool
	}{
		{"404 fallback", 404, "", true, true, false},
		{"405 fallback", 405, "", true, true, false},
		{"401 no fallback", 401, "", false, false, true},
		{"403 no fallback", 403, "", false, false, true},
		{"500 no fallback", 500, "", false, false, true},
		{"redirect no fallback", 302, "", false, false, true},
		{"object body", 200, `{"status_code":200,"body":` + healthyClaudeQuota + `}`, false, true, false},
		{"missing status", 200, `{"body":` + healthyClaudeQuota + `}`, false, false, false},
		{"duplicate status", 200, `{"status_code":429,"status_code":200,"body":` + healthyClaudeQuota + `}`, false, false, false},
		{"oversized", 200, strings.Repeat("x", claudeQuotaResponseLimit+1), false, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				} else if payload["authIndex"] != "index" || payload["method"] != "GET" || payload["url"] != "https://api.anthropic.com/api/oauth/usage" {
					t.Errorf("unexpected request: %v", payload)
				}
				if r.URL.Path == "/v0/management/api-call" {
					fmt.Fprintf(w, `{"status_code":200,"body":%q}`, healthyClaudeQuota)
					return
				}
				if tc.status == 302 {
					w.Header().Set("Location", "/redirect-target")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.response))
			}))
			defer s.Close()
			got, err := VerifyClaudeSharedQuota(context.Background(), s.URL, "key", "index")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("got (%v, %v), want (%v, error=%v)", got, err, tc.want, tc.wantErr)
			}
			wantPaths := 1
			if tc.fallback { wantPaths = 2 }
			if len(paths) != wantPaths || paths[0] != "/v8/management/requests/api-call" || (tc.fallback && paths[1] != "/v0/management/api-call") {
				t.Fatalf("unexpected paths: %v", paths)
			}
		})
	}
}
