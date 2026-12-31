package model

import (
	"strings"
	"testing"
)

// The install-generated Client Key is the v1.x shape: "sk-" and 64
// [A-Za-z0-9]. Every other shape is a different credential and must never be
// staged as a default destination's only key.
func TestInitialClientKeyShapeIsExact(t *testing.T) {
	valid := "sk-" + strings.Repeat("aB3", 21) + "Z"
	if len(valid) != InitialClientKeyLength || !ValidInitialClientKey(valid) {
		t.Fatalf("valid install key rejected: %q", valid)
	}
	for name, value := range map[string]string{
		"empty":          "",
		"prefix only":    "sk-",
		"short":          valid[:len(valid)-1],
		"long":           valid + "A",
		"no prefix":      "cp" + valid[2:],
		"workspace key":  "cpamp_sk_" + strings.Repeat("a", 64),
		"hex uppercase":  "sk-" + strings.Repeat("A", 63) + "-",
		"space":          "sk-" + strings.Repeat("a", 63) + " ",
		"newline":        valid[:len(valid)-1] + "\n",
		"unicode digit":  "sk-" + strings.Repeat("a", 63) + "\u00b2",
		"separator char": "sk-" + strings.Repeat("a", 63) + "_",
	} {
		if ValidInitialClientKey(value) {
			t.Fatalf("%s accepted as an install key", name)
		}
	}
}

func TestWorkspaceClientKeyShapeIsExact(t *testing.T) {
	valid := "cpamp_sk_" + strings.Repeat("ab", 32)
	if !ValidWorkspaceClientKey(valid) || !ValidCanonicalClientKey(valid) {
		t.Fatalf("valid workspace key rejected: %q", valid)
	}
	for _, value := range []string{
		"cpamp_sk_" + strings.Repeat("ab", 31),
		"cpamp_sk_" + strings.Repeat("A", 64),
		"sk-" + strings.Repeat("a", 64),
		"",
	} {
		if ValidWorkspaceClientKey(value) {
			t.Fatalf("workspace shape accepted %q", value)
		}
	}
	if !ValidCanonicalClientKey("sk-"+strings.Repeat("a", 64)) || ValidCanonicalClientKey("cpamp_sk_"+strings.Repeat("z", 64)) {
		t.Fatal("canonical shape union is wrong")
	}
}

// Only the shape-owning prefix and the last four characters may be rendered.
func TestMaskedClientKeyKeepsOnlyPrefixAndLastFour(t *testing.T) {
	install := "sk-" + strings.Repeat("aB3", 21) + "Z"
	if got := MaskedClientKey(install); got != "sk-…"+install[len(install)-4:] {
		t.Fatalf("install mask = %q", got)
	}
	workspace := "cpamp_sk_" + strings.Repeat("ab", 32)
	if got := MaskedClientKey(workspace); got != "cpamp_sk_…"+workspace[len(workspace)-4:] {
		t.Fatalf("workspace mask = %q", got)
	}
	if MaskedClientKey("not a client key") != "" {
		t.Fatal("invalid secret produced a preview")
	}
}

// A key this Manager did not mint has the source CPA's own shape, so it is
// rendered as the ellipsis and the last four characters it shares with the
// canonical policy — never more than a quarter of the secret.
func TestMaskedImportedClientKeyKeepsTheLastFourOrNothing(t *testing.T) {
	for secret, want := range map[string]string{
		"sk-adopt-source-key-01":     "…y-01",
		"source-client-two":          "…-two",
		"short":                      "…",
		"123456789012345":            "…",
		"1234567890123456":           "…3456",
		"0123456789abcdef0123456789": "…6789",
	} {
		if got := MaskedImportedClientKey(secret); got != want {
			t.Fatalf("imported mask of %q = %q, want %q", secret, got, want)
		}
	}
	// Runes, not bytes: the last four characters of a non-ASCII secret are never
	// a split code point.
	if got := MaskedImportedClientKey("ključ-初-a1ü2-üöä-asdf"); got != "…asdf" {
		t.Fatalf("rune mask = %q", got)
	}
}

func TestIsExampleClientKey(t *testing.T) {
	for _, value := range []string{"your-api-key-1", "your-api-key-2", "your-api-key-3"} {
		if !IsExampleClientKey(value) {
			t.Fatalf("expected example key %q to match", value)
		}
	}
	for _, value := range []string{"", "your-api-key", "your-api-key-4", "my-your-api-key-1", " your-api-key-1", "YOUR-API-KEY-1"} {
		if IsExampleClientKey(value) {
			t.Fatalf("unexpected example key match for %q", value)
		}
	}
}

func TestLooksLikeBcryptHash(t *testing.T) {
	validSuffix := strings.Repeat("aB./0123456789", 3) + "abcdefghijk" // 42 + 11 = 53 chars
	for _, value := range []string{
		"$2a$10$" + validSuffix,
		"$2b$12$" + validSuffix,
		"$2y$04$" + validSuffix,
	} {
		if len(value) != 60 || !LooksLikeBcryptHash(value) {
			t.Fatalf("valid bcrypt shape %q (len=%d) rejected", value, len(value))
		}
	}
	for _, value := range []string{
		"$2a$10$" + validSuffix[:52],       // 59 chars
		"$2a$10$" + validSuffix + "A",      // 61 chars
		"$2c$10$" + validSuffix,            // invalid version
		"$2a$1a$" + validSuffix,            // non-digit cost
		"$2a$10$" + validSuffix[:52] + "+", // '+' is outside [./A-Za-z0-9]
		"plaintext-secret-value",
		"",
	} {
		if LooksLikeBcryptHash(value) {
			t.Fatalf("non-bcrypt value %q matched", value)
		}
	}
}

func TestCustomAndManagedClientKeyValidation(t *testing.T) {
	validWorkspace := "cpamp_sk_" + strings.Repeat("a1", 32)
	validInstall := "sk-" + strings.Repeat("aB3", 21) + "Z"
	for _, value := range []string{
		"12345678",
		"sk-custom-key-01",
		strings.Repeat("k", CustomClientKeyMaxLength),
		`!#$%&'()*+,-./0123456789:;<=>?@[\]^_` + "`" + `{|}~`,
		validWorkspace,
		validInstall,
	} {
		if !ValidCustomClientKey(value) {
			t.Fatalf("valid custom client key %q rejected", value)
		}
		if !ValidManagedClientKey(value) {
			t.Fatalf("valid managed client key %q rejected", value)
		}
	}

	bcryptVal := "$2b$10$abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXY12"
	for name, value := range map[string]string{
		"empty":           "",
		"too short":       "1234567",
		"too long":        strings.Repeat("k", CustomClientKeyMaxLength+1),
		"space inside":    "custom key 1",
		"leading space":   " custom-key-1",
		"trailing space":  "custom-key-1 ",
		"tab":             "custom\tkey-1",
		"newline":         "custom\nkey-1",
		"carriage return": "custom\rkey-1",
		"del control":     "custom-key-\x7f",
		"double quote":    `custom"key-1`,
		"non-ascii":       "custom-key-ü1",
		"example key 1":   "your-api-key-1",
		"example key 2":   "your-api-key-2",
		"example key 3":   "your-api-key-3",
		"bcrypt digest":   bcryptVal,
	} {
		if ValidCustomClientKey(value) {
			t.Fatalf("invalid custom client key (%s) accepted: %q", name, value)
		}
		if ValidManagedClientKey(value) {
			t.Fatalf("invalid managed client key (%s) accepted: %q", name, value)
		}
	}

	// Backward-compatibility check: canonical validators still reject custom keys.
	if ValidWorkspaceClientKey("custom-client-key-01") || ValidInitialClientKey("custom-client-key-01") || ValidCanonicalClientKey("custom-client-key-01") {
		t.Fatal("canonical validators accepted non-canonical custom key")
	}
}

func TestMaskedAnyClientKey(t *testing.T) {
	workspace := "cpamp_sk_" + strings.Repeat("ab", 32)
	install := "sk-" + strings.Repeat("aB3", 21) + "Z"
	for secret, want := range map[string]string{
		"":                    "",
		workspace:             "cpamp_sk_…abab",
		install:               "sk-…aB3Z",
		"12345678":            "…",
		"123456789012345":     "…",
		"1234567890123456":    "…3456",
		"my-custom-key-value": "…alue",
	} {
		if got := MaskedAnyClientKey(secret); got != want {
			t.Fatalf("MaskedAnyClientKey(%q) = %q, want %q", secret, got, want)
		}
	}
}
