package model

import "strings"

// The Manager mints exactly two canonical Client Key shapes. A workspace key is
// created by the Key workspace; the install key is generated once by a Fresh
// New Managed installation so CPA never starts with client authentication
// disabled. Both are real CPA client credentials, so the same shape rules bind
// the Manager, the Runtime destination and every CPA read-back.
const (
	// WorkspaceClientKeyPrefix introduces a Key workspace secret.
	WorkspaceClientKeyPrefix = "cpamp_sk_"
	// WorkspaceClientKeyLength is the prefix plus 64 lowercase hex characters.
	WorkspaceClientKeyLength = len(WorkspaceClientKeyPrefix) + 64
	// InitialClientKeyPrefix introduces the install-generated secret, matching
	// the v1.x default-install key.
	InitialClientKeyPrefix = "sk-"
	// InitialClientKeyRandomLength is the number of [A-Za-z0-9] characters the
	// install key carries after its prefix.
	InitialClientKeyRandomLength = 64
	// InitialClientKeyLength is the complete install-generated secret length.
	InitialClientKeyLength = len(InitialClientKeyPrefix) + InitialClientKeyRandomLength
	// MaskedClientKeyEllipsis separates a safe prefix from the last characters.
	MaskedClientKeyEllipsis = "…"
	// CustomClientKeyMinLength is the minimum byte length of a user-supplied Client Key.
	CustomClientKeyMinLength = 8
	// CustomClientKeyMaxLength is the maximum byte length of a user-supplied Client Key.
	CustomClientKeyMaxLength = 256
)

// ValidInitialClientKey reports whether secret is the install-generated Client
// Key shape: "sk-" followed by exactly 64 [A-Za-z0-9] characters.
func ValidInitialClientKey(secret string) bool {
	if len(secret) != InitialClientKeyLength || !strings.HasPrefix(secret, InitialClientKeyPrefix) {
		return false
	}
	for _, character := range secret[len(InitialClientKeyPrefix):] {
		if !isASCIIAlnum(character) {
			return false
		}
	}
	return true
}

// ValidWorkspaceClientKey reports whether secret is a Key workspace secret:
// "cpamp_sk_" followed by exactly 64 lowercase hex characters.
func ValidWorkspaceClientKey(secret string) bool {
	if len(secret) != WorkspaceClientKeyLength || !strings.HasPrefix(secret, WorkspaceClientKeyPrefix) {
		return false
	}
	for _, character := range secret[len(WorkspaceClientKeyPrefix):] {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

// ValidCanonicalClientKey reports whether secret is one of the two shapes the
// Manager persists as a canonical Client Key.
func ValidCanonicalClientKey(secret string) bool {
	return ValidWorkspaceClientKey(secret) || ValidInitialClientKey(secret)
}

// IsExampleClientKey reports whether secret matches one of CPA's template
// placeholder keys that trigger CPA safe mode.
func IsExampleClientKey(secret string) bool {
	switch secret {
	case "your-api-key-1", "your-api-key-2", "your-api-key-3":
		return true
	default:
		return false
	}
}

// LooksLikeBcryptHash reports whether secret matches the 60-character bcrypt
// digest format ($2a$, $2b$, $2y$) used by CPA for hashed management secrets.
func LooksLikeBcryptHash(secret string) bool {
	if len(secret) != 60 || secret[0] != '$' || secret[3] != '$' || secret[6] != '$' {
		return false
	}
	if secret[1] != '2' || (secret[2] != 'a' && secret[2] != 'b' && secret[2] != 'y') {
		return false
	}
	if secret[4] < '0' || secret[4] > '9' || secret[5] < '0' || secret[5] > '9' {
		return false
	}
	for i := 7; i < len(secret); i++ {
		b := secret[i]
		if !(b == '.' || b == '/' || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')) {
			return false
		}
	}
	return true
}

// ValidCustomClientKey reports whether secret satisfies the user-supplied
// Client Key contract: 8..256 visible ASCII bytes excluding double quotes, not
// an example template key, and not a bcrypt digest.
func ValidCustomClientKey(secret string) bool {
	if len(secret) < CustomClientKeyMinLength || len(secret) > CustomClientKeyMaxLength {
		return false
	}
	for i := range len(secret) {
		b := secret[i]
		if b < 0x21 || b > 0x7E || b == '"' {
			return false
		}
	}
	if IsExampleClientKey(secret) || LooksLikeBcryptHash(secret) {
		return false
	}
	return true
}

// ValidManagedClientKey reports whether secret is either a Manager-minted
// canonical Client Key or a valid user-supplied custom Client Key.
func ValidManagedClientKey(secret string) bool {
	return ValidCanonicalClientKey(secret) || ValidCustomClientKey(secret)
}

// MaskedClientKey is the only Client Key rendering that may leave the Manager:
// the shape-owning prefix, an ellipsis and the last four characters.
func MaskedClientKey(secret string) string {
	if !ValidCanonicalClientKey(secret) {
		return ""
	}
	prefix := WorkspaceClientKeyPrefix
	if ValidInitialClientKey(secret) {
		prefix = InitialClientKeyPrefix
	}
	return prefix + MaskedClientKeyEllipsis + secret[len(secret)-4:]
}

// MaskedImportedClientKey is the only rendering of a Client Key this Manager did
// not mint: a key an adopted destination already carried, whose shape is the
// source CPA's and therefore not one of this Manager's two canonical shapes.
//
// The last four characters are what an operator recognises, so they are kept
// exactly as for a canonical key — but only once the secret is long enough for
// four characters to be a small fraction of it. A secret shorter than
// minImportedMaskLength is rendered as the ellipsis alone rather than disclosed.
func MaskedImportedClientKey(secret string) string {
	runes := []rune(secret)
	if len(runes) < minImportedMaskLength {
		return MaskedClientKeyEllipsis
	}
	return MaskedClientKeyEllipsis + string(runes[len(runes)-4:])
}

// MaskedAnyClientKey renders the masked preview for any non-empty Client Key:
// canonical keys keep their shape-owning prefix, while custom and imported keys
// keep at most the last four characters behind an ellipsis.
func MaskedAnyClientKey(secret string) string {
	if secret == "" {
		return ""
	}
	if masked := MaskedClientKey(secret); masked != "" {
		return masked
	}
	return MaskedImportedClientKey(secret)
}

// minImportedMaskLength is the shortest imported secret whose last four
// characters may be shown: a quarter of the secret at most.
const minImportedMaskLength = 16

func isASCIIAlnum(character rune) bool {
	return character >= '0' && character <= '9' || character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}
