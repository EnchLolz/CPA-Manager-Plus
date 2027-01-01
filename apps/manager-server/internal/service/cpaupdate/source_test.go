package cpaupdate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func sourceWithResponse(t *testing.T, status int, body []byte, requests *atomic.Int32) *officialReleaseSource {
	t.Helper()
	return &officialReleaseSource{client: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		if request.URL.String() != OfficialLatestReleaseURL || request.URL.Scheme != "https" {
			t.Fatalf("release request URL = %q", request.URL.String())
		}
		return &http.Response{
			StatusCode: status,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(body)),
			Request:    request,
		}, nil
	})}}
}

func TestOfficialReleaseSourceAcceptsOnlyCanonicalStableRelease(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "draft", body: `{"tag_name":"v8.3.4","draft":true,"prerelease":false}`},
		{name: "prerelease flag", body: `{"tag_name":"v8.3.4","draft":false,"prerelease":true}`},
		{name: "missing draft flag", body: `{"tag_name":"v8.3.4","prerelease":false}`},
		{name: "missing prerelease flag", body: `{"tag_name":"v8.3.4","draft":false}`},
		{name: "tag without v", body: `{"tag_name":"8.3.4","draft":false,"prerelease":false}`},
		{name: "short tag", body: `{"tag_name":"v8.3","draft":false,"prerelease":false}`},
		{name: "prerelease tag", body: `{"tag_name":"v8.3.4-rc.1","draft":false,"prerelease":false}`},
		{name: "leading zero", body: `{"tag_name":"v8.03.4","draft":false,"prerelease":false}`},
		{name: "trailing JSON", body: `{"tag_name":"v8.3.4","draft":false,"prerelease":false} {}`},
		{name: "v9 release", body: `{"tag_name":"v9.0.0","draft":false,"prerelease":false}`},
		{name: "v7 release", body: `{"tag_name":"v7.3.4","draft":false,"prerelease":false}`},
		{name: "below v8.0.55 floor", body: `{"tag_name":"v8.0.54","draft":false,"prerelease":false}`},
		{name: "below v8.0.55 floor without v", body: `{"tag_name":"8.0.54","draft":false,"prerelease":false}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			_, err := sourceWithResponse(t, http.StatusOK, []byte(test.body), &requests).LatestStable(t.Context())
			if err == nil {
				t.Fatal("LatestStable() accepted invalid release")
			}
			if requests.Load() != 1 {
				t.Fatalf("requests = %d, want 1", requests.Load())
			}
		})
	}
}

func TestOfficialReleaseSourceNormalizesTagAndBoundsResponse(t *testing.T) {
	var requests atomic.Int32
	source := sourceWithResponse(
		t,
		http.StatusOK,
		[]byte(`{"tag_name":"v8.3.4","draft":false,"prerelease":false,"assets":[{"browser_download_url":"https://untrusted.invalid/ignored"}]}`),
		&requests,
	)
	release, err := source.LatestStable(t.Context())
	if err != nil || release.Version != "8.3.4" || release.ReleaseURL != "https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.3.4" {
		t.Fatalf("LatestStable() = %#v, %v", release, err)
	}

	oversized := []byte(strings.Repeat("x", officialReleaseMaxBodyBytes+1))
	_, err = sourceWithResponse(t, http.StatusOK, oversized, &requests).LatestStable(context.Background())
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized response error = %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
}

func TestOfficialReleaseSourceEnforcesMinimumCPAVersionBoundary(t *testing.T) {
	var requests atomic.Int32
	if _, err := sourceWithResponse(
		t,
		http.StatusOK,
		[]byte(`{"tag_name":"v8.0.54","draft":false,"prerelease":false}`),
		&requests,
	).LatestStable(t.Context()); !errors.Is(err, errUnsupportedCPAMajor) {
		t.Fatalf("LatestStable(v8.0.54) error = %v, want errUnsupportedCPAMajor", err)
	}
	if _, err := sourceWithResponse(
		t,
		http.StatusOK,
		[]byte(`{"tag_name":"8.0.54","draft":false,"prerelease":false}`),
		&requests,
	).LatestStable(t.Context()); err == nil {
		t.Fatal("LatestStable(8.0.54) accepted unprefixed tag below floor")
	}
	for _, validTag := range []struct {
		tag  string
		want string
	}{
		{tag: "v8.0.55", want: "8.0.55"},
		{tag: "v8.0.56", want: "8.0.56"},
	} {
		got, err := sourceWithResponse(
			t,
			http.StatusOK,
			[]byte(`{"tag_name":"`+validTag.tag+`","draft":false,"prerelease":false}`),
			&requests,
		).LatestStable(t.Context())
		if err != nil || got.Version != validTag.want {
			t.Fatalf("LatestStable(%q) = (%#v, %v), want (%q, nil)", validTag.tag, got, err, validTag.want)
		}
	}
	if _, err := parseSupportedUpdateVersion("8.0.54"); !errors.Is(err, errUnsupportedCPAMajor) {
		t.Fatalf("parseSupportedUpdateVersion(8.0.54) = %v, want errUnsupportedCPAMajor", err)
	}
	if _, err := parseSupportedUpdateVersion("v8.0.54"); err == nil {
		t.Fatal("parseSupportedUpdateVersion(v8.0.54) accepted v-prefixed version")
	}
	for _, supported := range []string{"8.0.55", "8.0.56"} {
		if _, err := parseSupportedUpdateVersion(supported); err != nil {
			t.Fatalf("parseSupportedUpdateVersion(%q) unexpected error = %v", supported, err)
		}
	}
}

func TestOfficialReleaseSourceExtractsAndSanitizesReleaseMetadata(t *testing.T) {
	var requests atomic.Int32
	payload := `{"tag_name":"v8.3.9","draft":false,"prerelease":false,"body":` +
		`"\r\n## What's Changed\r\n*\tfix: handle reconnect\u0000\u001b\u007f\u0085\u009b cleanly\r\n* feat: improve retry\r\n",` +
		`"html_url":"https://evil.example/phish","published_at":"2026-12-26T08:15:00Z"}`
	got, err := sourceWithResponse(t, http.StatusOK, []byte(payload), &requests).LatestStable(t.Context())
	if err != nil {
		t.Fatalf("LatestStable() error = %v", err)
	}
	if got.Version != "8.3.9" {
		t.Fatalf("Version = %q, want 8.3.9", got.Version)
	}
	wantNotes := "## What's Changed\n*\tfix: handle reconnect cleanly\n* feat: improve retry"
	if got.ReleaseNotes != wantNotes {
		t.Fatalf("ReleaseNotes = %q, want %q", got.ReleaseNotes, wantNotes)
	}
	if err := validateReleaseNotes(got.ReleaseNotes); err != nil {
		t.Fatalf("validateReleaseNotes(sanitized) = %v", err)
	}
	if got.ReleaseURL != "https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.3.9" {
		t.Fatalf("ReleaseURL = %q", got.ReleaseURL)
	}
	if got.PublishedAt == nil || got.PublishedAt.Format("2006-01-02T15:04:05Z") != "2026-12-26T08:15:00Z" {
		t.Fatalf("PublishedAt = %v", got.PublishedAt)
	}

	if gotInvalidUTF8 := sanitizeReleaseNotes("hello\xffworld\u009b!"); gotInvalidUTF8 != "helloworld!" {
		t.Fatalf("sanitizeReleaseNotes(invalid utf8 + C1) = %q, want %q", gotInvalidUTF8, "helloworld!")
	}
	for _, bad := range []string{"foo\x00bar", "foo\x1bbar", "foo\x7fbar", "foo\u0085bar", "foo\u009bbar", "foo\rbar"} {
		if err := validateReleaseNotes(bad); err == nil {
			t.Fatalf("validateReleaseNotes(%q) accepted control character", bad)
		}
	}

	longNotes := strings.Repeat("更新", maxPersistedReleaseNotesBytes)
	sanitized := sanitizeReleaseNotes(longNotes)
	if len([]byte(sanitized)) > maxPersistedReleaseNotesBytes || !strings.HasSuffix(sanitized, "…") {
		t.Fatalf("sanitized len = %d, suffix ok = %v", len([]byte(sanitized)), strings.HasSuffix(sanitized, "…"))
	}
	if err := validateReleaseNotes(sanitized); err != nil {
		t.Fatalf("validateReleaseNotes(truncated) = %v", err)
	}
}

func TestSanitizeReleaseNotesStripsCPAAssetBoilerplate(t *testing.T) {
	boilerplate := strings.Join([]string{
		"<!-- cliproxyapi-linux-release-assets:start -->",
		"## Linux release assets",
		"",
		"- `CLIProxyAPI_<version>_linux_<arch>.tar.gz` is the default Linux build.",
		"",
		"## FreeBSD release assets",
		"",
		"- `CLIProxyAPI_<version>_freebsd_aarch64_no-plugin.tar.gz` is the FreeBSD arm64 build.",
		"",
		"<!-- cliproxyapi-linux-release-assets:end -->",
	}, "\n")

	withChangelog := boilerplate + "\n\n## Changelog\n\n- fix(pluginhost): refresh priority (af50119cc)\n"
	got := sanitizeReleaseNotes(withChangelog)
	want := "## Changelog\n\n- fix(pluginhost): refresh priority (af50119cc)"
	if got != want {
		t.Fatalf("sanitizeReleaseNotes(withChangelog) = %q, want %q", got, want)
	}

	if gotOnly := sanitizeReleaseNotes(boilerplate); gotOnly != "" {
		t.Fatalf("sanitizeReleaseNotes(boilerplate only) = %q, want empty", gotOnly)
	}

	unclosed := "<!-- cliproxyapi-linux-release-assets:start -->\n## Changelog\n- fix: keep me"
	if gotUnclosed := sanitizeReleaseNotes(unclosed); !strings.Contains(gotUnclosed, "fix: keep me") {
		t.Fatalf("sanitizeReleaseNotes(unclosed) = %q, want preserved changelog", gotUnclosed)
	}

	orphanAndStray := "<!-- cliproxyapi-linux-release-assets:start -->\n## Changelog\n- fix: keep before\n\n" +
		boilerplate +
		"\n- fix: keep after\n<!-- cliproxyapi-linux-release-assets:end -->"
	pass1 := sanitizeReleaseNotes(orphanAndStray)
	pass2 := sanitizeReleaseNotes(pass1)
	for _, out := range []string{pass1, pass2} {
		if !strings.Contains(out, "fix: keep before") || !strings.Contains(out, "fix: keep after") {
			t.Fatalf("sanitizeReleaseNotes(orphan start + stray end) dropped real changelog: %q", out)
		}
		if strings.Contains(out, "CLIProxyAPI_<version>_linux_<arch>.tar.gz") ||
			strings.Contains(out, "cliproxyapi-linux-release-assets") {
			t.Fatalf("sanitizeReleaseNotes(orphan start + stray end) retained noise/markers: %q", out)
		}
	}
	if pass1 != pass2 {
		t.Fatalf("sanitizeReleaseNotes not idempotent: pass1=%q pass2=%q", pass1, pass2)
	}

	paddedReal := strings.Repeat("a", maxPersistedReleaseNotesBytes-20)
	if gotBudget := sanitizeReleaseNotes(boilerplate + "\n\n" + paddedReal); gotBudget != paddedReal {
		t.Fatalf("boilerplate consumed persistence byte budget: len=%d, want %d", len(gotBudget), len(paddedReal))
	}
}
