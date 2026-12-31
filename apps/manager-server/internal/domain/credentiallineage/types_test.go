package credentiallineage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
)

func TestNormalizeProvider(t *testing.T) {
	cases := map[string]string{
		"codex":            "codex",
		" Codex ":          "codex",
		"gemini_cli":       "gemini-cli",
		"x-ai":             "xai",
		"X_AI":             "xai",
		"grok":             "xai",
		"antigravity":      "antigravity",
		"workbuddy_wechat": "workbuddy-wechat",
	}
	for input, want := range cases {
		if got := NormalizeProvider(input); got != want {
			t.Fatalf("NormalizeProvider(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestLineageLinkKeyAndValidation(t *testing.T) {
	base := LineageLink{
		Provider:        "Codex",
		CredentialKind:  CredentialKindOAuthFile,
		OldAuthIndex:    "ABCDEF0123456789",
		OldFileName:     "Team-A.json",
		OldSourceAuthID: "Team-A.json",
		NewAuthIndex:    "0011223344556677",
		NewFileName:     "Team-A.json",
		NewSourceAuthID: "Team-A.json",
		ProvenanceKind:  ProvenanceUpgradeVerified,
		ValidFromMS:     100,
		ValidUntilMS:    200,
		CreatedAtMS:     300,
		UpdatedAtMS:     300,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("base.Validate() unexpected error: %v", err)
	}

	lowerIdx := base
	lowerIdx.OldAuthIndex = "abcdef0123456789"
	lowerIdx.NewAuthIndex = "0011223344556677"
	if base.ComputeLineageKey() != lowerIdx.ComputeLineageKey() {
		t.Fatalf("expected case-insensitive auth_index in lineage key: %q vs %q", base.ComputeLineageKey(), lowerIdx.ComputeLineageKey())
	}

	diffCaseFile := base
	diffCaseFile.OldFileName = "team-a.json"
	if base.ComputeLineageKey() == diffCaseFile.ComputeLineageKey() {
		t.Fatal("expected filename case to remain distinct in ComputeLineageKey")
	}
	withDifferentSource := base
	withDifferentSource.OldSourceAuthID = ""
	withDifferentSource.NewSourceAuthID = "Other-ID"
	if base.ComputeLineageKey() != withDifferentSource.ComputeLineageKey() {
		t.Fatal("source IDs must not change the graph edge key")
	}
	withMember := base
	withMember.MemberDiscriminator = "Member"
	withLowerMember := withMember
	withLowerMember.MemberDiscriminator = "member"
	if withMember.ComputeLineageKey() == withLowerMember.ComputeLineageKey() {
		t.Fatal("member discriminator case must be preserved")
	}

	// Length-prefix injection safety: moving ":" across fields must not collide.
	a := base
	a.OldFileName = "x:y"
	a.NewFileName = "z"
	b := base
	b.OldFileName = "x"
	b.NewFileName = "y:z"
	if a.ComputeLineageKey() == b.ComputeLineageKey() {
		t.Fatal("length-prefixed ComputeLineageKey collided across field boundaries")
	}

	selfLink := base
	selfLink.NewAuthIndex = strings.ToLower(base.OldAuthIndex)
	selfLink.NewFileName = base.OldFileName
	selfLink.NewSourceAuthID = "Different-ID"
	if err := selfLink.Validate(); !errors.Is(err, ErrSelfLink) {
		t.Fatalf("self-link error = %v, want ErrSelfLink", err)
	}
	selfLink.NewFileName = strings.ToLower(base.OldFileName)
	if err := selfLink.Validate(); err != nil {
		t.Fatalf("case-distinct filename is a different node: %v", err)
	}

	badWindow := base
	badWindow.ValidFromMS = 300
	badWindow.ValidUntilMS = 200
	if err := badWindow.Validate(); !errors.Is(err, ErrInvalidLineage) {
		t.Fatalf("invalid window error = %v, want ErrInvalidLineage", err)
	}

	badKind := base
	badKind.CredentialKind = "unknown"
	if err := badKind.Validate(); !errors.Is(err, ErrInvalidLineage) {
		t.Fatalf("invalid credential kind error = %v, want ErrInvalidLineage", err)
	}
}

func TestExtractObservationFromAuthFile(t *testing.T) {
	t.Run("extracts non-secret fields and omits tokens", func(t *testing.T) {
		raw := map[string]any{
			"id":                     "gemini-a.json",
			"name":                   "gemini-a.json",
			"auth_index":             "old-idx-1",
			"provider":               "gemini_cli",
			"email":                  "alice@example.com",
			"gemini_virtual_project": "proj-alpha-42",
			"access_token":           "ya29.super-secret-token",
			"refresh_token":          "1//super-secret-refresh",
			"id_token":               "eyJhbGciOiJSUzI1NiJ9.secret",
		}
		file := cpaauthfiles.FromMap(raw)
		obs, ok := ExtractObservationFromAuthFile(file, 1700000000000)
		if !ok {
			t.Fatal("ExtractObservationFromAuthFile returned ok=false")
		}
		if obs.Provider != "gemini-cli" {
			t.Fatalf("Provider = %q, want gemini-cli", obs.Provider)
		}
		if obs.ProjectIDSnapshot != "proj-alpha-42" {
			t.Fatalf("ProjectIDSnapshot = %q, want proj-alpha-42", obs.ProjectIDSnapshot)
		}
		if obs.AccountSnapshot != "alice@example.com" {
			t.Fatalf("AccountSnapshot = %q, want alice@example.com", obs.AccountSnapshot)
		}
		if obs.CredentialKind != CredentialKindOAuthFile || obs.RuntimeOnly {
			t.Fatalf("CredentialKind/RuntimeOnly = (%q, %v), want (oauth_file, false)", obs.CredentialKind, obs.RuntimeOnly)
		}
		encoded, _ := json.Marshal(obs)
		for _, secret := range []string{"ya29.super-secret-token", "1//super-secret-refresh", "eyJhbGciOiJSUzI1NiJ9.secret"} {
			if strings.Contains(string(encoded), secret) {
				t.Fatalf("serialized observation leaked secret %q: %s", secret, string(encoded))
			}
		}
	})

	t.Run("rejects conflicting codex identity payloads", func(t *testing.T) {
		file := cpaauthfiles.FromMap(map[string]any{
			"id":               "codex-a.json",
			"name":             "codex-a.json",
			"auth_index":       "idx-codex-1",
			"provider":         "codex",
			"account_id":       "ws-1",
			"metadata":         map[string]any{"account_id": "ws-2"},
			"account_snapshot": "tom@example.com",
		})
		if !file.AccountIDInvalid {
			t.Fatal("expected test fixture to trigger AccountIDInvalid")
		}
		if _, ok := ExtractObservationFromAuthFile(file, 1000); ok {
			t.Fatal("expected ExtractObservationFromAuthFile to reject AccountIDInvalid payload")
		}
	})

	t.Run("plugin virtual derives discriminator from id or unambiguous uuid account_id/email", func(t *testing.T) {
		byID := cpaauthfiles.FromMap(map[string]any{
			"id":           "virtual-member-1",
			"name":         "shared-plugin.json",
			"auth_index":   "v-idx-1",
			"provider":     "codex",
			"runtime_only": true,
			"account_id":   "01955555-aaaa-bbbb-cccc-123456789012",
			"email":        "Tom@Example.COM",
		})
		obs, ok := ExtractObservationFromAuthFile(byID, 2000)
		if !ok {
			t.Fatal("expected ok=true for unambiguous plugin_virtual")
		}
		if obs.CredentialKind != CredentialKindPluginVirtual || !obs.RuntimeOnly {
			t.Fatalf("got (%q, %v), want (plugin_virtual, true)", obs.CredentialKind, obs.RuntimeOnly)
		}
		if !strings.Contains(obs.MemberDiscriminator, "id:virtual-member-1") ||
			!strings.Contains(obs.MemberDiscriminator, "acct:01955555-aaaa-bbbb-cccc-123456789012") ||
			!strings.Contains(obs.MemberDiscriminator, "member:tom@example.com") {
			t.Fatalf("unexpected MemberDiscriminator = %q", obs.MemberDiscriminator)
		}

		indistinguishable := cpaauthfiles.FromMap(map[string]any{
			"id":           "shared-plugin.json",
			"name":         "shared-plugin.json",
			"auth_index":   "v-idx-2",
			"provider":     "antigravity",
			"runtime_only": true,
		})
		obs2, ok := ExtractObservationFromAuthFile(indistinguishable, 2000)
		if !ok {
			t.Fatal("expected observation to still extract with empty discriminator")
		}
		if obs2.MemberDiscriminator != "" {
			t.Fatalf("expected empty MemberDiscriminator for indistinguishable virtual auth, got %q", obs2.MemberDiscriminator)
		}

		conflictingRaw := cpaauthfiles.FromMap(map[string]any{
			"id":           "shared-plugin.json",
			"name":         "shared-plugin.json",
			"auth_index":   "v-idx-3",
			"provider":     "antigravity",
			"runtime_only": true,
			"email":        "a@example.com",
			"account":      "b@example.com",
		})
		if _, status := ExtractObservationDetailed(conflictingRaw, 2000); status != BlockedInvalid {
			t.Fatalf("conflicting raw emails: status = %v, want BlockedInvalid", status)
		}
	})
}

func TestInventoryCaptureFileDigestVerification(t *testing.T) {
	capture := InventoryCapture{
		CaptureID:          "src-inv-1700000000123-000000000001",
		UpgradeOperationID: 1,
		SourceBaseURL:      "http://127.0.0.1:8317",
		CapturedAtMS:       1700000000123,
		Items: []InventoryObservation{
			{
				SourceAuthID:      "codex-tom.json",
				AuthIndex:         "old-codex-idx",
				Provider:          "codex",
				PhysicalName:      "codex-tom.json",
				AccountSnapshot:   "tom@example.com",
				AccountIDSnapshot: "ws-tom",
				CredentialKind:    CredentialKindOAuthFile,
			},
		},
	}

	path := filepath.Join(t.TempDir(), "capture.json")
	if err := WriteInventoryCaptureFile(path, capture); err != nil {
		t.Fatalf("WriteInventoryCaptureFile: %v", err)
	}

	loaded, err := ReadInventoryCaptureFile(path)
	if err != nil {
		t.Fatalf("ReadInventoryCaptureFile: %v", err)
	}
	if loaded.SourceBaseURL != "http://127.0.0.1:8317" {
		t.Fatalf("unexpected SourceBaseURL %q", loaded.SourceBaseURL)
	}
	if len(loaded.Items) != 1 || loaded.Items[0].AuthIndex != "old-codex-idx" {
		t.Fatalf("unexpected loaded items: %+v", loaded.Items)
	}

	rawBytes, err := MarshalInventoryCaptureFile(capture)
	if err != nil {
		t.Fatalf("MarshalInventoryCaptureFile: %v", err)
	}
	tampered := strings.Replace(string(rawBytes), "old-codex-idx", "tampered-idx", 1)
	if _, err := ParseInventoryCaptureFile([]byte(tampered)); !errors.Is(err, ErrInvalidLineage) {
		t.Fatalf("expected ErrInvalidLineage on tampered capture file, got %v", err)
	}
}

func TestSanitizeBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		" https://user:password@example.com:8317/api?token=value#private ": "https://example.com:8317/api",
		"http://example.com?":                            "http://example.com",
		"https://user:password@exa%mple.com/?secret=1#x": "",
		"https:user:password@example.com?secret=1":       "",
	} {
		if got := sanitizeBaseURL(raw); got != want {
			t.Errorf("sanitizeBaseURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestExtractObservationDetailedAPIKeyAndIdentity(t *testing.T) {
	for _, token := range []string{"bEaReR fake value", "1//refresh", "ya29.access", "sk-example", "AIzaFake", "eyJFiction", strings.Repeat("a", 513)} {
		file := cpaauthfiles.File{
			Provider: "Gemini_CLI", Name: "Team.json", ID: "Source-ID", AuthIndex: "ABCD", AccountSnapshot: token,
			Raw: map[string]any{"project_id": token, "metadata": map[string]any{"projectId": token}},
		}
		obs, status := ExtractObservationDetailed(file, 100)
		if status != Extracted || obs.ProjectIDSnapshot != "" || obs.AccountSnapshot != "" || !containsSecretLikeToken(token) {
			t.Errorf("token-shaped snapshot was not filtered: status=%v length=%d", status, len(token))
		}
	}
	file := cpaauthfiles.File{Provider: "Gemini_CLI", Name: "Team.json", ID: "Source-ID", AccountSnapshot: "Team display", Raw: map[string]any{
		"account_type": "API_KEY", "email": "User@Example.com", "account": "Team display",
	}}
	if _, status := ExtractObservationDetailed(file, 100); status != SkippedConfigAPIKey {
		t.Fatalf("config-only key status = %v", status)
	}
	file.AuthIndex = "ABCD"
	file.Raw["attributes"] = map[string]any{"plugin_virtual": "true"}
	obs, status := ExtractObservationDetailed(file, 100)
	if status != Extracted || obs.CredentialKind != CredentialKindPluginVirtual || obs.AccountSnapshot != "user@example.com" ||
		obs.AuthIndex != "abcd" || obs.PhysicalName != "Team.json" || obs.SourceAuthID != "Source-ID" || obs.Provider != "gemini-cli" {
		t.Fatalf("expected normalized virtual observation, got %+v (status %v)", obs, status)
	}
	file.AccountSnapshot = "other@example.com"
	if _, status := ExtractObservationDetailed(file, 100); status != BlockedInvalid {
		t.Fatalf("conflicting snapshot status = %v", status)
	}
	file.AccountSnapshot = "Team display"
	for _, invalidate := range []func(*cpaauthfiles.File){
		func(f *cpaauthfiles.File) { f.AccountIDInvalid = true },
		func(f *cpaauthfiles.File) { f.AccountSnapshotInvalid = true },
		func(f *cpaauthfiles.File) { f.AuthIndex = "" },
		func(f *cpaauthfiles.File) { f.Provider = "" },
	} {
		invalid := file
		invalidate(&invalid)
		if obs, status := ExtractObservationDetailed(invalid, 100); status != BlockedInvalid || obs.PhysicalName != "Team.json" {
			t.Fatalf("blocked row lost its file locator: %+v (status %v)", obs, status)
		}
	}
}

func TestExtractPlainEmail(t *testing.T) {
	if got, ok := ExtractPlainEmail("User+Team@Example.COM", "file.json"); !ok || got != "user+team@example.com" {
		t.Fatalf("plain email = (%q, %v)", got, ok)
	}
	for _, raw := range []string{"", "USER@EXAMPLE.COM", "antigravity-user@example.com.JSON", "user@nodot", "@example.com", "user@", "a@b@example.com", "user@example.com.", "x/user@example.com", "x\\user@example.com", "user @example.com", "User<user@example.com>"} {
		if _, ok := ExtractPlainEmail(raw, "user@example.com"); ok {
			t.Errorf("unexpected email accepted: %q", raw)
		}
	}
}

func TestInventoryCaptureFilePathGuards(t *testing.T) {
	dir := t.TempDir()
	capture := InventoryCapture{CaptureID: "src-inv-1-000000000001", CapturedAtMS: 1}
	realPath := filepath.Join(dir, "capture.json")
	if err := WriteInventoryCaptureFile(realPath, capture); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"usage.sqlite", "db-wal", "db-shm", "db-journal", "upgrade.manager.lock", "DATA.KEY"} {
		if err := WriteInventoryCaptureFile(filepath.Join(dir, name), capture); !errors.Is(err, ErrInvalidLineage) {
			t.Errorf("write reserved name %q: %v", name, err)
		}
	}
	if _, err := ReadInventoryCaptureFile(dir); !errors.Is(err, ErrInvalidLineage) {
		t.Fatalf("read directory: %v", err)
	}
	oversize := filepath.Join(dir, "oversize.json")
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxCaptureFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadInventoryCaptureFile(oversize); !errors.Is(err, ErrInvalidLineage) {
		t.Fatalf("read oversized capture: %v", err)
	}
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "link.json")
		if err := os.Symlink(realPath, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := ReadInventoryCaptureFile(link); err == nil {
			t.Fatal("read followed a capture symlink")
		}
		if err := WriteInventoryCaptureFile(link, capture); !errors.Is(err, ErrInvalidLineage) {
			t.Fatalf("write symlink: %v", err)
		}
	})
}

func TestExtractPinnedCPAFileOwnership(t *testing.T) {
	const name = "antigravity-alice@example.com.json"
	for _, tc := range []struct {
		name   string
		fields map[string]any
		status ExtractionStatus
		kind   CredentialKind
		proven bool
	}{
		{"physical file", map[string]any{"source": "file", "path": "/root/.cli-proxy-api/" + name, "size": json.Number("123"), "modtime": "2026-01-02T03:04:05.123456Z"}, Extracted, CredentialKindOAuthFile, true},
		{"missing size", map[string]any{"source": "file", "path": "/auth/" + name, "modtime": "2026-01-02T03:04:05Z"}, Extracted, CredentialKindOAuthFile, false},
		{"missing modtime", map[string]any{"source": "file", "path": "/auth/" + name, "size": 123}, Extracted, CredentialKindOAuthFile, false},
		{"size overflow", map[string]any{"source": "file", "path": "/auth/" + name, "size": json.Number("9223372036854775808"), "modtime": "2026-01-02T03:04:05Z"}, Extracted, CredentialKindOAuthFile, false},
		{"logical file alias", map[string]any{"source": "file", "path": "/root/.cli-proxy-api/other.json"}, BlockedInvalid, "", false},
		{"source without path", map[string]any{"source": "file"}, BlockedInvalid, "", false},
		{"path without source", map[string]any{"path": "/root/.cli-proxy-api/" + name}, BlockedInvalid, "", false},
		{"unknown source", map[string]any{"source": "other", "path": "/root/.cli-proxy-api/" + name}, BlockedInvalid, "", false},
		{"attribute path and unix milliseconds", map[string]any{"source": "file", "size": 123, "modtime": json.Number("1767323045000"), "attributes": map[string]any{"path": "/root/.cli-proxy-api/" + name}}, Extracted, CredentialKindOAuthFile, true},
		{"plugin flag", map[string]any{"source": "file", "path": "/root/.cli-proxy-api/parent.json", "plugin_virtual": true}, Extracted, CredentialKindPluginVirtual, false},
		{"virtual source attribute", map[string]any{"source": "file", "attributes": map[string]any{"virtual_source": "/root/auth/parent.json"}}, Extracted, CredentialKindPluginVirtual, false},
		{"memory oauth", map[string]any{"source": "memory"}, Extracted, CredentialKindPluginVirtual, false},
		{"memory api key", map[string]any{"source": "memory", "account_type": "api_key"}, SkippedConfigAPIKey, "", false},
		{"minimal", nil, Extracted, CredentialKindOAuthFile, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{"id": name, "name": name, "auth_index": "abcdef0123456789", "provider": "antigravity", "account_type": "oauth", "account": "alice@example.com", "runtime_only": false}
			for k, v := range tc.fields {
				raw[k] = v
			}
			o, status := ExtractObservationDetailed(cpaauthfiles.FromMap(raw), 1768000000000)
			if status != tc.status || (status == Extracted && (o.CredentialKind != tc.kind || o.FileBackedProven != tc.proven)) {
				t.Fatalf("observation=%+v status=%v", o, status)
			}
			if tc.name == "physical file" && (o.FileModTimeMS != 1767323045123 || o.FileSizeBytes != 123) {
				t.Fatalf("wrong file proof: %+v", o)
			}
			if tc.name == "attribute path and unix milliseconds" && o.FileModTimeMS != 1767323045000 {
				t.Fatalf("wrong unix timestamp: %d", o.FileModTimeMS)
			}
			wantBacking := ""
			if tc.name == "virtual source attribute" {
				wantBacking = "parent.json"
			}
			if o.BackingSourceName != wantBacking {
				t.Fatalf("backing = %q, want %q", o.BackingSourceName, wantBacking)
			}
			if encoded, _ := json.Marshal(o); strings.Contains(string(encoded), "/root/") {
				t.Fatal("observation retained the absolute path")
			}
		})
	}
}

func TestCaptureAndLineageRejectSecretShapedValues(t *testing.T) {
	base := InventoryCapture{CaptureID: "src-inv-10-000000000001", UpgradeOperationID: 1, SourceBaseURL: "https://source.example.com", CapturedAtMS: 10,
		Items: []InventoryObservation{{Provider: "antigravity", AuthIndex: "old", PhysicalName: "file.json", AccountSnapshot: "DisplayLabel"}}}
	if err := base.Validate(); err != nil {
		t.Fatalf("bounded account identifier should be accepted: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*InventoryCaptureFile)
	}{
		{"project token", func(f *InventoryCaptureFile) { f.Items[0].ProjectIDSnapshot = "1//fixture-refresh" }},
		{"account key", func(f *InventoryCaptureFile) { f.Items[0].AccountIDSnapshot = "AIzaFixtureOnly" }},
		{"opaque account", func(f *InventoryCaptureFile) { f.Items[0].AccountIDSnapshot = strings.Repeat("X", 40) }},
		{"embedded CPA token", func(f *InventoryCaptureFile) { f.Items[0].AccountSnapshot = "Display (cpa_fixture)" }},
		{"free-form account", func(f *InventoryCaptureFile) { f.Items[0].AccountSnapshot = "Team display label" }},
		{"free-form unicode account", func(f *InventoryCaptureFile) { f.Items[0].AccountSnapshot = "测试账户显示标签示例名称" }},
		{"embedded GitHub token", func(f *InventoryCaptureFile) { f.Items[0].SourceAuthID = "display [GHP_fixture]" }},
		{"embedded opaque token", func(f *InventoryCaptureFile) { f.Items[0].AccountSnapshot = "Display " + strings.Repeat("x", 24) }},
		{"oversize spaced account", func(f *InventoryCaptureFile) { f.Items[0].AccountSnapshot = strings.Repeat("display ", 80) }},
		{"embedded URL key", func(f *InventoryCaptureFile) { f.SourceBaseURL = "https://source.example.com/ya29.fixture" }},
		{"capture id mismatch", func(f *InventoryCaptureFile) { f.Items[0].CaptureID = "src-inv-10-000000000002" }},
		{"arbitrary hex capture id", func(f *InventoryCaptureFile) { f.CaptureID = strings.Repeat("a", 64) }},
		{"legacy capture id", func(f *InventoryCaptureFile) { f.CaptureID = "cap-1" }},
		{"operation mismatch", func(f *InventoryCaptureFile) { f.Items[0].UpgradeOperationID = 2 }},
		{"URL mismatch", func(f *InventoryCaptureFile) { f.Items[0].SourceBaseURL = "https://other.example.com" }},
		{"time mismatch", func(f *InventoryCaptureFile) { f.Items[0].CapturedAtMS++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := BuildInventoryCaptureFile(base)
			if err != nil {
				t.Fatal(err)
			}
			tc.change(&f)
			f.SHA256, err = computeCaptureFileDigest(f)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = ParseInventoryCaptureFile(data); !errors.Is(err, ErrInvalidLineage) {
				t.Fatalf("valid digest admitted invalid capture: %v", err)
			}
		})
	}
	link := LineageLink{Provider: "antigravity", CredentialKind: CredentialKindOAuthFile, OldFileName: "file.json", NewFileName: "file.json", OldAuthIndex: "old", NewAuthIndex: "new", ProvenanceKind: ProvenanceOperatorConfirmed}
	for _, mutate := range []func(*LineageLink){
		func(l *LineageLink) { l.ProjectIDSnapshot = "eyJfixture" },
		func(l *LineageLink) { l.AccountIDSnapshot = "sk-fixture" },
		func(l *LineageLink) { l.AccountSnapshot = "Team display label" },
		func(l *LineageLink) { l.RevokeReason = "operator note; Bearer fixture-token" },
		func(l *LineageLink) { l.EvidenceSummary = strings.Repeat("long note ", 60) },
		func(l *LineageLink) { l.RevokeReason = "operator note; cpa_fixture" },
		func(l *LineageLink) { l.EvidenceSummary = "mode=operator_confirmed;reason_code=tag:ghp_fixture" },
		func(l *LineageLink) { l.EvidenceSummary = "note_sha256=" + strings.Repeat("a", 64) },
		func(l *LineageLink) { l.EvidenceSummary = "note=otherwise-valid" },
		func(l *LineageLink) { l.EvidenceSummary = "receipt_sha256=not-a-digest" },
		func(l *LineageLink) { l.EvidenceSummary = "note=" + strings.Repeat("a", 64) },
	} {
		invalid := link
		mutate(&invalid)
		if err := invalid.Validate(); !errors.Is(err, ErrInvalidLineage) {
			t.Fatalf("unsafe link accepted: %v", err)
		}
	}
}

func TestCaptureOutputNeverReplacesExistingFile(t *testing.T) {
	valid, err := MarshalInventoryCaptureFile(InventoryCapture{CaptureID: "src-inv-1-000000000001", CapturedAtMS: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, original := range []string{"not a capture", string(valid)} {
		path := filepath.Join(t.TempDir(), "inventory.json")
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, err := range []error{ValidateInventoryCaptureOutput(path), WriteInventoryCaptureFile(path, InventoryCapture{CaptureID: "src-inv-1-000000000002", CapturedAtMS: 1})} {
			if !errors.Is(err, ErrInvalidLineage) || !strings.Contains(err.Error(), "capture output path already exists; choose a new --out path") {
				t.Fatalf("wrong refusal: %v", err)
			}
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != original {
			t.Fatalf("existing file changed: %v", err)
		}
	}
}

func TestInventoryCaptureValidatesCPAHostnames(t *testing.T) {
	for _, u := range []string{"http://cpa-source.example.com:8317", "https://cpamp-v1.internal.example.com", "http://cpa-prod.internal", "http://[::1]:8317"} {
		capture := InventoryCapture{CaptureID: "src-inv-1-000000000001", CapturedAtMS: 1, SourceBaseURL: u,
			Items: []InventoryObservation{{Provider: "codex", PhysicalName: "file.json", AuthIndex: "old"}}}
		if err := capture.Validate(); err != nil {
			t.Errorf("capture for %s: %v", u, err)
		}
	}
	for _, u := range []string{"http://cpa_source.example.com", "http://-source.example.com", "http://source-.example.com", "http://source..com", "http://" + strings.Repeat("a", 64) + ".com", "http://" + strings.Repeat(strings.Repeat("a", 63)+".", 4) + "com"} {
		if ValidateBaseURLText(u) {
			t.Errorf("accepted invalid host in %s", u)
		}
	}
}

func TestValidateOperatorReasonCodes(t *testing.T) {
	for _, reason := range []string{"", "operator_confirmed", "operator_revoked", "replaced_credential", "false-positive", "manual.unlink"} {
		if !ValidateOperatorReason(reason) {
			t.Errorf("rejected reason code %q", reason)
		}
	}
	for _, reason := range []string{"operator confirmed", "Operator_confirmed", "1operator", " operator_confirmed", "operator_revoked\n", "manual/unlink", strings.Repeat("a", 65)} {
		if ValidateOperatorReason(reason) {
			t.Errorf("accepted malformed reason code %q", reason)
		}
	}
}

func TestExtractPlainEmailAndAccountSnapshotRejectMalformedMailboxes(t *testing.T) {
	for _, valid := range []string{
		"alice@example.com",
		"a@b.test",
		"user+tag.1_2@sub-domain.example.org",
		"firstname.lastname+codex@example.com",
		"alexandria.montgomery-smith@example.com",
		strings.Repeat("a", 64) + "@example.com",
	} {
		if _, ok := ExtractPlainEmail(valid, "other.json"); !ok {
			t.Errorf("rejected valid email %q", valid)
		}
		if !ValidateAccountSnapshot(valid) || !ValidateBoundedNonSecret(valid, 256) || !ValidateIdentifierField(valid) {
			t.Errorf("validators rejected valid email %q", valid)
		}
		link := LineageLink{
			Provider: "antigravity", CredentialKind: CredentialKindOAuthFile,
			OldAuthIndex: "old-idx", OldFileName: "ag.json",
			NewAuthIndex: "new-idx", NewFileName: "ag.json",
			AccountSnapshot: valid, ProvenanceKind: ProvenanceOperatorConfirmed, Status: LinkStatusActive,
		}
		if err := link.Validate(); err != nil {
			t.Errorf("LineageLink.Validate rejected valid email %q: %v", valid, err)
		}
	}
	for _, malformed := range []string{
		"team!label@work.example",
		"\u212a@example.com",
		"bad..dots@example.com",
		".leading@example.com",
		"trailing.@example.com",
		"user@bad..example.com",
		"user@-bad.example.com",
		"user@bad-.example.com",
		"user@example.123",
		"user@example.c",
		"sk-secret123@example.com",
		strings.Repeat("a", 65) + "@example.com",
		strings.Repeat("a", 20) + "@" + strings.Repeat("b.", 120) + "com",
		"user@sub_domain.example.com",
		"antigravity-alice@example.com.json",
	} {
		if got, ok := ExtractPlainEmail(malformed, "other.json"); ok {
			t.Errorf("ExtractPlainEmail accepted malformed %q as %q", malformed, got)
		}
		if ValidateAccountSnapshot(malformed) && (strings.Contains(malformed, "!") || strings.Contains(malformed, "sk-") || len(malformed) > 128) {
			t.Errorf("ValidateAccountSnapshot accepted unsafe malformed label %q", malformed)
		}
		link := LineageLink{
			Provider: "antigravity", CredentialKind: CredentialKindOAuthFile,
			OldAuthIndex: "old-idx", OldFileName: "ag.json",
			NewAuthIndex: "new-idx", NewFileName: "ag.json",
			AccountSnapshot: malformed, ProvenanceKind: ProvenanceOperatorConfirmed, Status: LinkStatusActive,
		}
		if strings.Contains(malformed, "!") || strings.Contains(malformed, "sk-") || len(malformed) > 128 {
			if err := link.Validate(); !errors.Is(err, ErrInvalidLineage) {
				t.Errorf("LineageLink.Validate accepted unsafe malformed email snapshot %q: %v", malformed, err)
			}
		}
	}
}

func TestValidateCaptureIDRejectsMalformedTimestamps(t *testing.T) {
	if !ValidateCaptureID("src-inv-1735000000000-abcdef012345") {
		t.Fatal("rejected valid capture ID")
	}
	for _, bad := range []string{
		"src-inv-01-abcdef012345",
		"src-inv-0-abcdef012345",
		"src-inv-99999999999999999999-abcdef012345",
		"src-inv--abcdef012345",
		strings.Repeat("a", 64),
	} {
		if ValidateCaptureID(bad) {
			t.Errorf("ValidateCaptureID accepted malformed ID %q", bad)
		}
	}
}
