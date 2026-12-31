package pluginstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreSourceURLMatching(t *testing.T) {
	validCPAMP := []struct {
		url        string
		isExactDef bool
	}{
		{CPAMPStoreSourceURL, true},
		{"  " + CPAMPStoreSourceURL + "  ", true},
		{"HTTPS://RAW.GITHUBUSERCONTENT.COM/cpamp-hq/plugins-store/main/registry.json", true},
		{CPAMPStoreOfficialSubSourceURL, false},
		{CPAMPStoreCommunitySubSourceURL, false},
	}
	for _, tc := range validCPAMP {
		if !IsCPAMPStoreSourceURL(tc.url) {
			t.Fatalf("IsCPAMPStoreSourceURL(%q) = false, want true", tc.url)
		}
		if got := IsExactDefaultCPAMPStoreSourceURL(tc.url); got != tc.isExactDef {
			t.Fatalf("IsExactDefaultCPAMPStoreSourceURL(%q) = %v, want %v", tc.url, got, tc.isExactDef)
		}
	}

	invalidCPAMP := []string{
		"",
		"http://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json",
		"https://raw.githubusercontent.com:443/cpamp-hq/plugins-store/main/registry.json",
		"https://user@raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json?ref=1",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json?",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json#frag",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry.json/",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/registry%2ejson",
		"https://raw.githubusercontent.com/CPAMP-HQ/plugins-store/main/registry.json",
		"https://raw.githubusercontent.com/router-for-me/cpa-plugins/main/registry.json",
		"https://example.com/cpamp-hq/plugins-store/main/registry.json",
		"https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/adapted.json",
	}
	for _, raw := range invalidCPAMP {
		if IsCPAMPStoreSourceURL(raw) {
			t.Fatalf("IsCPAMPStoreSourceURL(%q) = true, want false", raw)
		}
		if IsExactDefaultCPAMPStoreSourceURL(raw) {
			t.Fatalf("IsExactDefaultCPAMPStoreSourceURL(%q) = true, want false", raw)
		}
	}
}

func TestCanonicalGitHubRepository(t *testing.T) {
	validCases := []struct {
		raw        string
		wantOwner  string
		wantRepo   string
		wantCanon  string
		isCPAMP    bool
		isOfficial bool
	}{
		{
			raw:       "https://github.com/cpamp-hq/workbuddy",
			wantOwner: "cpamp-hq", wantRepo: "workbuddy",
			wantCanon: "https://github.com/cpamp-hq/workbuddy",
			isCPAMP:   true,
		},
		{
			raw:       "  HTTPS://GitHub.com/CPAMP-HQ/My.Plugin_1  ",
			wantOwner: "cpamp-hq", wantRepo: "my.plugin_1",
			wantCanon: "https://github.com/cpamp-hq/my.plugin_1",
			isCPAMP:   true,
		},
		{
			raw:        "https://github.com/router-for-me/official-plugin",
			wantOwner:  "router-for-me",
			wantRepo:   "official-plugin",
			wantCanon:  "https://github.com/router-for-me/official-plugin",
			isOfficial: true,
		},
		{
			raw:       "https://github.com/community-author/plugin-x",
			wantOwner: "community-author", wantRepo: "plugin-x",
			wantCanon: "https://github.com/community-author/plugin-x",
		},
	}
	for _, tc := range validCases {
		owner, repo, canon, ok := CanonicalGitHubRepository(tc.raw)
		if !ok {
			t.Fatalf("CanonicalGitHubRepository(%q) failed", tc.raw)
		}
		if owner != tc.wantOwner || repo != tc.wantRepo || canon != tc.wantCanon {
			t.Fatalf("CanonicalGitHubRepository(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, owner, repo, canon, tc.wantOwner, tc.wantRepo, tc.wantCanon)
		}
		if got := IsCPAMPRepository(tc.raw); got != tc.isCPAMP {
			t.Fatalf("IsCPAMPRepository(%q) = %v, want %v", tc.raw, got, tc.isCPAMP)
		}
		if got := IsOfficialRepository(tc.raw); got != tc.isOfficial {
			t.Fatalf("IsOfficialRepository(%q) = %v, want %v", tc.raw, got, tc.isOfficial)
		}
	}

	rejected := []string{
		"",
		"http://github.com/cpamp-hq/workbuddy",
		"https://github.com:443/cpamp-hq/workbuddy",
		"https://evil.github.com/cpamp-hq/workbuddy",
		"https://cpamp-hq@github.com/other/repo",
		"https://github.com/cpamp-hq/workbuddy.git",
		"https://github.com/cpamp-hq/workbuddy.GIT",
		"https://github.com/cpamp-hq/workbuddy/",
		"https://github.com/cpamp-hq/workbuddy/tree/main",
		"https://github.com/cpamp-hq",
		"https://github.com//cpamp-hq/workbuddy",
		"https://github.com/cpamp-hq/../other",
		"https://github.com/cpamp-hq/repo..name",
		"https://github.com/cpamp-hq\\workbuddy",
		"https://github.com/cpamp-hq/workbuddy?tab=readme",
		"https://github.com/cpamp-hq/workbuddy?",
		"https://github.com/cpamp-hq/workbuddy#readme",
		"https://github.com/cpamp-hq/workbuddy%2Fextra",
		"https://github.com/%63pamp-hq/workbuddy",
		"https://github.com/-bad-owner/workbuddy",
		"https://github.com/cpamp-hq/.",
		"https://github.com/cpamp-hq/..",
	}
	for _, raw := range rejected {
		if _, _, _, ok := CanonicalGitHubRepository(raw); ok {
			t.Fatalf("CanonicalGitHubRepository(%q) = ok, want rejected", raw)
		}
		if IsCPAMPRepository(raw) {
			t.Fatalf("IsCPAMPRepository(%q) = true, want false", raw)
		}
	}
}

func TestReconcileStoreSources(t *testing.T) {
	origRetired := RetiredCPAMPStoreSourceURLs
	t.Cleanup(func() { RetiredCPAMPStoreSourceURLs = origRetired })
	RetiredCPAMPStoreSourceURLs = []string{"https://raw.githubusercontent.com/cpamp-hq/plugins-store/legacy/registry.json"}

	t.Run("enable appends default and preserves custom", func(t *testing.T) {
		next, changed := ReconcileStoreSources([]string{"https://custom.example/plugins.json"}, true)
		if !changed {
			t.Fatal("expected changed=true")
		}
		want := []string{"https://custom.example/plugins.json", CPAMPStoreSourceURL}
		if !stringSlicesEqual(next, want) {
			t.Fatalf("got %v, want %v", next, want)
		}
	})

	t.Run("enable no-op when already canonical", func(t *testing.T) {
		in := []string{"https://custom.example/plugins.json", CPAMPStoreSourceURL}
		next, changed := ReconcileStoreSources(in, true)
		if changed {
			t.Fatalf("expected changed=false, got next=%v", next)
		}
	})

	t.Run("enable deduplicates trims and removes retired", func(t *testing.T) {
		in := []string{
			"  ",
			"HTTPS://RAW.GITHUBUSERCONTENT.COM/cpamp-hq/plugins-store/main/registry.json",
			"https://raw.githubusercontent.com/cpamp-hq/plugins-store/legacy/registry.json",
			" https://custom.example/a.json ",
			CPAMPStoreSourceURL,
		}
		next, changed := ReconcileStoreSources(in, true)
		if !changed {
			t.Fatal("expected changed=true")
		}
		want := []string{CPAMPStoreSourceURL, "https://custom.example/a.json"}
		if !stringSlicesEqual(next, want) {
			t.Fatalf("got %v, want %v", next, want)
		}
	})

	t.Run("disable removes default and retired while preserving custom", func(t *testing.T) {
		in := []string{
			CPAMPStoreSourceURL,
			"https://custom.example/a.json",
			"https://raw.githubusercontent.com/cpamp-hq/plugins-store/legacy/registry.json",
			CPAMPStoreOfficialSubSourceURL,
		}
		next, changed := ReconcileStoreSources(in, false)
		if !changed {
			t.Fatal("expected changed=true")
		}
		want := []string{"https://custom.example/a.json", CPAMPStoreOfficialSubSourceURL}
		if !stringSlicesEqual(next, want) {
			t.Fatalf("got %v, want %v", next, want)
		}
	})

	t.Run("disable empty stays unchanged", func(t *testing.T) {
		next, changed := ReconcileStoreSources(nil, false)
		if changed || len(next) != 0 {
			t.Fatalf("got next=%v changed=%v, want empty unchanged", next, changed)
		}
	})
}

func TestParseAdaptedDocumentAndLookup(t *testing.T) {
	raw := `{
		"schema_version": 1,
		"plugins": [
			{
				"id": "workbuddy",
				"repository": "https://github.com/Router-For-Me/WorkBuddy",
				"tier": "native",
				"capabilities": ["manifest-v1", "dark-logo", "unknown-cap", "dark-logo"],
				"verified_version": "1.2.0",
				"min_cpamp_version": "2.0.0-rc.1",
				"min_cpa_version": "8.1.29",
				"verified_at": "2026-12-21",
				"notes": "Verified native kit"
			},
			{
				"id": "bad-native",
				"repository": "https://github.com/community/bad-native",
				"tier": "native",
				"capabilities": ["dark-logo", "same-origin-verified"]
			},
			{
				"id": "good-compat",
				"repository": "https://github.com/community/good-compat",
				"tier": "compatible",
				"capabilities": ["same-origin-verified"]
			},
			{
				"id": "bad-tier",
				"repository": "https://github.com/community/bad-tier",
				"tier": "verified",
				"capabilities": ["manifest-v1"]
			},
			{
				"id": "bad-repo",
				"repository": "https://evil.example/cpamp-hq/bad-repo",
				"tier": "compatible",
				"capabilities": ["same-origin-verified"]
			}
		]
	}`

	idx, err := ParseAdaptedDocument([]byte(raw))
	if err != nil {
		t.Fatalf("ParseAdaptedDocument failed: %v", err)
	}

	entry, ok := idx.Lookup("workbuddy", "https://github.com/router-for-me/workbuddy")
	if !ok {
		t.Fatal("expected workbuddy to match")
	}
	if entry.Tier != "native" || !stringSlicesEqual(entry.Capabilities, []string{"manifest-v1", "dark-logo"}) {
		t.Fatalf("unexpected workbuddy entry: %+v", entry)
	}
	// Mutating returned slice must not affect cached index.
	entry.Capabilities[0] = "tampered"
	entry2, _ := idx.Lookup("workbuddy", "https://github.com/router-for-me/workbuddy")
	if entry2.Capabilities[0] != "manifest-v1" {
		t.Fatalf("Lookup did not clone capabilities slice: %+v", entry2.Capabilities)
	}

	if _, ok := idx.Lookup("workbuddy", "https://github.com/impostor/workbuddy"); ok {
		t.Fatal("expected repository mismatch to fail lookup")
	}
	if _, ok := idx.Lookup("bad-native", "https://github.com/community/bad-native"); ok {
		t.Fatal("expected native tier without Tier 2 cap to be excluded")
	}
	if _, ok := idx.Lookup("good-compat", "https://github.com/community/good-compat"); !ok {
		t.Fatal("expected compatible entry to match")
	}
	if _, ok := idx.Lookup("bad-tier", "https://github.com/community/bad-tier"); ok {
		t.Fatal("expected invalid tier to be excluded")
	}
	if _, ok := idx.Lookup("bad-repo", "https://evil.example/cpamp-hq/bad-repo"); ok {
		t.Fatal("expected non-github repo to be excluded")
	}

	for _, badDoc := range []string{
		`not json`,
		`{"schema_version": 2, "plugins": []}`,
		`{"schema_version": 1, "plugins": null}`,
		`{"schema_version": 1, "plugins": []} trailing`,
	} {
		if _, err := ParseAdaptedDocument([]byte(badDoc)); err == nil {
			t.Fatalf("expected error for invalid doc %q", badDoc)
		}
	}
}

func TestAdaptedCacheLifecycleAndDefenses(t *testing.T) {
	var hits atomic.Int32
	var mode atomic.Int32 // 0=ok, 1=invalid_schema, 2=oversized, 3=500, 4=redirect_evil

	validBody := `{
		"schema_version": 1,
		"plugins": [{
			"id": "demo",
			"repository": "https://github.com/cpamp-hq/demo",
			"tier": "native",
			"capabilities": ["manifest-v1"]
		}]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(validBody))
		case 1:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"schema_version":99,"plugins":[]}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(strings.Repeat(" ", 1024)))
		case 3:
			w.WriteHeader(http.StatusInternalServerError)
		case 4:
			http.Redirect(w, r, "https://untrusted.example/adapted.json", http.StatusFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cache := NewAdaptedCacheWithOptions(AdaptedCacheOptions{
		URL:          srv.URL,
		TTL:          5 * time.Minute,
		ErrorBackoff: 30 * time.Second,
		MaxBodyBytes: 512,
		Now:          func() time.Time { return now },
	})

	// 1. Initial success
	idx := cache.Get(context.Background())
	if _, ok := idx.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
		t.Fatal("expected initial fetch to populate demo")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// 2. TTL hit avoids refetch
	now = now.Add(2 * time.Minute)
	_ = cache.Get(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("TTL hit should not refetch; hits = %d", hits.Load())
	}

	// 3. Expired + invalid schema falls back to stale cache and applies error backoff
	mode.Store(1)
	now = now.Add(4 * time.Minute)
	idx = cache.Get(context.Background())
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
	if _, ok := idx.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
		t.Fatal("expected fallback to last known good cache on invalid schema")
	}
	// Within error backoff window -> no refetch
	now = now.Add(10 * time.Second)
	_ = cache.Get(context.Background())
	if hits.Load() != 2 {
		t.Fatalf("expected backoff to prevent refetch; hits = %d", hits.Load())
	}

	// 4. Oversized body falls back to stale cache
	mode.Store(2)
	now = now.Add(31 * time.Second)
	idx = cache.Get(context.Background())
	if hits.Load() != 3 {
		t.Fatalf("hits = %d, want 3", hits.Load())
	}
	if _, ok := idx.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
		t.Fatal("expected fallback to stale cache on oversized body")
	}

	// 5. Upstream 500 falls back to stale cache
	mode.Store(3)
	now = now.Add(31 * time.Second)
	idx = cache.Get(context.Background())
	if hits.Load() != 4 {
		t.Fatalf("hits = %d, want 4", hits.Load())
	}
	if _, ok := idx.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
		t.Fatal("expected fallback to stale cache on 500")
	}

	// 6. Redirect to untrusted host is refused by default HTTP client policy
	mode.Store(4)
	freshCache := NewAdaptedCacheWithOptions(AdaptedCacheOptions{
		URL: srv.URL,
		Now: func() time.Time { return now },
	})
	freshIdx := freshCache.Get(context.Background())
	if _, ok := freshIdx.Lookup("demo", "https://github.com/cpamp-hq/demo"); ok {
		t.Fatal("expected untrusted redirect to fail cleanly and return empty index")
	}
}

func TestProjectStoreResponseBody(t *testing.T) {
	adapted, err := ParseAdaptedDocument([]byte(`{
		"schema_version": 1,
		"plugins": [
			{
				"id": "official-workbuddy",
				"repository": "https://github.com/router-for-me/workbuddy",
				"tier": "native",
				"capabilities": ["manifest-v1", "host-bridge-v1"],
				"verified_version": "1.2.0",
				"min_cpamp_version": "2.0.0-rc.1",
				"min_cpa_version": "8.1.29",
				"verified_at": "2026-12-21",
				"notes": "Cross-source adapted"
			},
			{
				"id": "cpamp-plugin",
				"repository": "https://github.com/cpamp-hq/cpamp-plugin",
				"tier": "compatible",
				"capabilities": ["same-origin-verified"]
			}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}

	input := `{
		"schema_version": 1,
		"large_int": 9007199254740993123,
		"extra_top": "keep-me",
		"sources": [
			{"id": "official", "name": "Official Store", "url": "https://raw.githubusercontent.com/router-for-me/plugins/main/registry.json"},
			{"id": "cpamp", "name": "raw.githubusercontent.com", "url": "` + CPAMPStoreSourceURL + `"}
		],
		"source_errors": [
			{"source_url": "` + CPAMPStoreCommunitySubSourceURL + `", "source_name": "raw.githubusercontent.com", "error": "timeout"},
			{"source_url": "https://custom.example/reg.json", "source_name": "custom.example", "error": "500"}
		],
		"plugins": [
			{
				"id": "cpamp-plugin",
				"source_url": "` + CPAMPStoreSourceURL + `",
				"source_name": "raw.githubusercontent.com",
				"repository": "https://github.com/cpamp-hq/cpamp-plugin",
				"custom_field": 42
			},
			{
				"id": "official-workbuddy",
				"source_url": "https://raw.githubusercontent.com/router-for-me/plugins/main/registry.json",
				"source_name": "Official Store",
				"repository": "https://github.com/router-for-me/workbuddy"
			},
			{
				"id": "cpamp-community-plugin",
				"source_url": "` + CPAMPStoreSourceURL + `",
				"source_name": "raw.githubusercontent.com",
				"repository": "https://github.com/someone/cpamp-community-plugin",
				"cpamp_adaptation": {"tier": "native", "capabilities": ["manifest-v1"]}
			},
			{
				"id": "official-workbuddy",
				"source_url": "https://custom.example/reg.json",
				"source_name": "Custom",
				"repository": "https://github.com/impostor/workbuddy",
				"cpamp_adaptation": {"tier": "native", "capabilities": ["manifest-v1"]}
			},
			{
				"id": "third-party-plugin",
				"source_url": "https://custom.example/reg.json",
				"source_name": "Custom",
				"repository": "https://github.com/other/third-party"
			}
		]
	}`

	out, ok := ProjectStoreResponseBody([]byte(input), adapted)
	if !ok {
		t.Fatal("ProjectStoreResponseBody returned ok=false")
	}

	if !strings.Contains(string(out), "9007199254740993123") {
		t.Fatalf("large integer precision lost in projection: %s", string(out))
	}

	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["extra_top"] != "keep-me" {
		t.Fatalf("unknown top-level field lost: %+v", doc["extra_top"])
	}

	sources := doc["sources"].([]any)
	s0 := sources[0].(map[string]any)
	s1 := sources[1].(map[string]any)
	if s0["is_cpamp"] != false || s0["name"] != "Official Store" {
		t.Fatalf("unexpected official source projection: %+v", s0)
	}
	if s1["is_cpamp"] != true || s1["name"] != CPAMPStoreSourceDisplayName {
		t.Fatalf("unexpected CPAMP source projection: %+v", s1)
	}

	errs := doc["source_errors"].([]any)
	e0 := errs[0].(map[string]any)
	e1 := errs[1].(map[string]any)
	if e0["is_cpamp"] != true || e0["source_name"] != CPAMPStoreSourceDisplayName {
		t.Fatalf("unexpected CPAMP source_error projection: %+v", e0)
	}
	if e1["is_cpamp"] != false || e1["source_name"] != "custom.example" {
		t.Fatalf("unexpected custom source_error projection: %+v", e1)
	}

	plugins := doc["plugins"].([]any)

	// 1. CPAMP official plugin
	p0 := plugins[0].(map[string]any)
	if p0["is_cpamp"] != true || p0["is_cpamp_repository"] != true || p0["source_name"] != CPAMPStoreSourceDisplayName {
		t.Fatalf("unexpected tier 1 plugin: %+v", p0)
	}
	if p0["custom_field"] != float64(42) {
		t.Fatalf("unknown plugin field lost: %+v", p0)
	}
	if adapt, ok := p0["cpamp_adaptation"].(map[string]any); !ok || adapt["tier"] != "compatible" {
		t.Fatalf("expected compatible adaptation on cpamp-plugin: %+v", p0["cpamp_adaptation"])
	}

	// 2. CPA official plugin with cross-source adaptation badge
	p1 := plugins[1].(map[string]any)
	if p1["is_cpamp"] != false || p1["is_cpamp_repository"] != false || p1["source_name"] != "Official Store" {
		t.Fatalf("unexpected tier 2 plugin: %+v", p1)
	}
	adapt1, ok := p1["cpamp_adaptation"].(map[string]any)
	if !ok || adapt1["tier"] != "native" || adapt1["verified_version"] != "1.2.0" {
		t.Fatalf("expected cross-source native adaptation on official-workbuddy: %+v", p1["cpamp_adaptation"])
	}
	if _, hasID := adapt1["id"]; hasID {
		t.Fatalf("projected cpamp_adaptation must not duplicate id: %+v", adapt1)
	}

	// 3. CPAMP community plugin (must NOT be trusted as cpamp_repository; pre-existing untrusted cpamp_adaptation stripped)
	p2 := plugins[2].(map[string]any)
	if p2["is_cpamp"] != true || p2["is_cpamp_repository"] != false || p2["source_name"] != CPAMPStoreSourceDisplayName {
		t.Fatalf("unexpected tier 3 plugin: %+v", p2)
	}
	if _, exists := p2["cpamp_adaptation"]; exists {
		t.Fatalf("untrusted upstream cpamp_adaptation should have been stripped: %+v", p2["cpamp_adaptation"])
	}

	// 4. Repository mismatch with matching plugin ID must NOT get adaptation badge
	p3 := plugins[3].(map[string]any)
	if _, exists := p3["cpamp_adaptation"]; exists {
		t.Fatalf("repo mismatch must not receive cpamp_adaptation: %+v", p3["cpamp_adaptation"])
	}

	// 5. Third-party plugin
	p4 := plugins[4].(map[string]any)
	if p4["is_cpamp"] != false || p4["is_cpamp_repository"] != false || p4["source_name"] != "Custom" {
		t.Fatalf("unexpected tier 5 plugin: %+v", p4)
	}

	// Invalid / non-object JSON returned untouched
	for _, raw := range []string{`[1,2,3]`, `null`, `"hello"`, `{invalid`} {
		got, ok := ProjectStoreResponseBody([]byte(raw), adapted)
		if ok || string(got) != raw {
			t.Fatalf("ProjectStoreResponseBody(%q) = (%q, %v), want untouched false", raw, string(got), ok)
		}
	}
}

func TestAdaptedCacheSingleflightDetachesLeaderCancellation(t *testing.T) {
	validBody := `{
		"schema_version": 1,
		"plugins": [{
			"id": "demo",
			"repository": "https://github.com/cpamp-hq/demo",
			"tier": "native",
			"capabilities": ["manifest-v1"]
		}]
	}`

	var hits atomic.Int32
	fetchStarted := make(chan struct{}, 1)
	releaseServer := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case fetchStarted <- struct{}{}:
		default:
		}
		<-releaseServer
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(validBody))
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var nowCalls atomic.Int32
	callerBEntered := make(chan struct{}, 1)
	cache := NewAdaptedCacheWithOptions(AdaptedCacheOptions{
		URL:          srv.URL,
		Client:       &http.Client{Timeout: 5 * time.Second},
		TTL:          5 * time.Minute,
		ErrorBackoff: 30 * time.Second,
		Now: func() time.Time {
			if nowCalls.Add(1) == 2 {
				select {
				case callerBEntered <- struct{}{}:
				default:
				}
			}
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()

	resultA := make(chan *AdaptedIndex, 1)
	go func() {
		resultA <- cache.Get(ctxA)
	}()

	select {
	case <-fetchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cold singleflight fetch to reach server")
	}

	resultB := make(chan *AdaptedIndex, 1)
	go func() {
		resultB <- cache.Get(context.Background())
	}()

	// Wait deterministically until caller B enters Get and attaches to the in-flight refresh.
	select {
	case <-callerBEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for waiter B to join in-flight refresh")
	}

	cancelA()

	select {
	case idxA := <-resultA:
		if _, ok := idxA.Lookup("demo", "https://github.com/cpamp-hq/demo"); ok {
			t.Fatal("canceled leader A unexpectedly received populated index while server was blocked")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled leader A did not return promptly")
	}

	// Unblock the upstream server; concurrent waiter B must receive the full fetched index.
	close(releaseServer)

	select {
	case idxB := <-resultB:
		if _, ok := idxB.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
			t.Fatal("waiter B did not receive full fetched AdaptedIndex after leader A canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter B did not complete after server unblocked")
	}

	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}

	// Advance past errorBackoff (30s) but stay inside TTL (5m): cache must still be fresh with no refetch.
	clockMu.Lock()
	now = now.Add(time.Minute)
	clockMu.Unlock()

	idxC := cache.Get(context.Background())
	if _, ok := idxC.Lookup("demo", "https://github.com/cpamp-hq/demo"); !ok {
		t.Fatal("subsequent caller C did not receive cached AdaptedIndex")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("errorBackoff was triggered unexpectedly; upstream hits = %d, want 1", got)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAdaptedCacheSingleflightClearsInFlightOnPanic(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32

	cache := NewAdaptedCacheWithOptions(AdaptedCacheOptions{
		URL: "https://raw.githubusercontent.com/cpamp-hq/plugins-store/main/adapted.json",
		Client: &http.Client{
			Timeout: time.Second,
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					panic("simulated transport panic")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: http.NoBody,
				}, nil
			}),
		},
		TTL:          5 * time.Minute,
		ErrorBackoff: 30 * time.Second,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})

	idx := cache.Get(context.Background())
	if idx == nil {
		t.Fatal("expected non-nil empty index after panic")
	}
	cache.mu.Lock()
	stillInFlight := cache.inFlight != nil
	cache.mu.Unlock()
	if stillInFlight {
		t.Fatal("c.inFlight was not cleared after refresh panic")
	}

	// Advance past errorBackoff and verify another refresh can proceed without deadlocking.
	clockMu.Lock()
	now = now.Add(31 * time.Second)
	clockMu.Unlock()
	_ = cache.Get(context.Background())
	if got := calls.Load(); got != 2 {
		t.Fatalf("transport calls = %d, want 2 after backoff", got)
	}
}
