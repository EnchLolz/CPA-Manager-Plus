package usageidentity

import "testing"

func TestReadCodexCooldownIdentity(t *testing.T) {
	tests := []struct {
		name          string
		raw           string
		snapshot      string
		wantWorkspace string
		wantMember    string
		wantPresent   bool
		wantValid     bool
	}{
		{
			name:        "empty evidence is absent and valid",
			raw:         "",
			snapshot:    "alice@example.com",
			wantPresent: false,
			wantValid:   true,
		},
		{
			name:        "unrelated provider metadata is absent and valid",
			raw:         `{"provider":"xai","code":"subscription:free-usage-exhausted"}`,
			snapshot:    "alice@example.com",
			wantPresent: false,
			wantValid:   true,
		},
		{
			name:          "valid workspace and matching member snapshot",
			raw:           `{"workspace":"workspace-1","member":"Alice@Example.com"}`,
			snapshot:      "alice@example.com",
			wantWorkspace: "workspace-1",
			wantMember:    "alice@example.com",
			wantPresent:   true,
			wantValid:     true,
		},
		{
			name:        "mismatched stored snapshot fails closed",
			raw:         `{"workspace":"workspace-1","member":"alice@example.com"}`,
			snapshot:    "bob@example.com",
			wantPresent: true,
			wantValid:   false,
		},
		{
			name:        "partial workspace without member fails closed",
			raw:         `{"workspace":"workspace-1"}`,
			snapshot:    "alice@example.com",
			wantPresent: true,
			wantValid:   false,
		},
		{
			name:        "non-string workspace fails closed",
			raw:         `{"workspace":123,"member":"alice@example.com"}`,
			snapshot:    "alice@example.com",
			wantPresent: true,
			wantValid:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotWorkspace, gotMember, gotPresent, gotValid := ReadCodexCooldownIdentity(tc.raw, tc.snapshot)
			if gotWorkspace != tc.wantWorkspace || gotMember != tc.wantMember || gotPresent != tc.wantPresent || gotValid != tc.wantValid {
				t.Fatalf(
					"ReadCodexCooldownIdentity(%q, %q) = (%q, %q, %v, %v), want (%q, %q, %v, %v)",
					tc.raw,
					tc.snapshot,
					gotWorkspace,
					gotMember,
					gotPresent,
					gotValid,
					tc.wantWorkspace,
					tc.wantMember,
					tc.wantPresent,
					tc.wantValid,
				)
			}
		})
	}
}
