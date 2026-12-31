package backfillreader

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

const (
	// SocketEnvironment names the Unix domain socket path for backfill-reader.
	SocketEnvironment = "CPAMP_BACKFILL_READER_SOCKET"
	// SourcePathEnvironment names the pinned legacy source SQLite file path.
	SourcePathEnvironment = "CPAMP_BACKFILL_SOURCE_PATH"
	// SourceSHA256Environment names the pinned 64-hex SHA-256 digest of the source SQLite file.
	SourceSHA256Environment = "CPAMP_BACKFILL_SOURCE_SHA256"
	// ForbiddenTargetDirEnvironment names the active v2 data directory excluded from source reads.
	ForbiddenTargetDirEnvironment = "CPAMP_BACKFILL_FORBIDDEN_TARGET_DIR"
	// AllowedSourceRootEnvironment names an optional approved root directory that
	// the resolved source database parent directory must stay within.
	AllowedSourceRootEnvironment = "CPAMP_BACKFILL_ALLOWED_SOURCE_ROOT"
	// ManagerUIDEnvironment names the Manager POSIX UID permitted to connect over UDS.
	ManagerUIDEnvironment = "CPAMP_BACKFILL_MANAGER_UID"
	// ManagerGIDEnvironment names the Manager POSIX GID permitted to connect over UDS.
	ManagerGIDEnvironment = "CPAMP_BACKFILL_MANAGER_GID"
	// DefaultManagerUID is the Docker Manager UID default (10002).
	DefaultManagerUID = 10002
	// DefaultManagerGID is the Docker Manager GID default (10002).
	DefaultManagerGID = 10002

	maxPOSIXID = uint64(math.MaxUint32 - 1)
)

var errManagerIdentityInvalid = errors.New("backfill_reader_manager_identity_invalid")

// ManagerIdentity names the POSIX UID and GID permitted to connect to the
// backfill-reader Unix domain socket alongside root (UID 0).
type ManagerIdentity struct {
	UID int
	GID int
}

// DefaultManagerIdentity returns the Docker Manager UID/GID default (10002:10002).
func DefaultManagerIdentity() ManagerIdentity {
	return ManagerIdentity{UID: DefaultManagerUID, GID: DefaultManagerGID}
}

// Validate checks that UID and GID are non-negative valid POSIX identifiers.
func (id ManagerIdentity) Validate() error {
	if id.UID < 0 || id.GID < 0 || uint64(id.UID) > maxPOSIXID || uint64(id.GID) > maxPOSIXID {
		return errManagerIdentityInvalid
	}
	return nil
}

// ParseManagerIdentity parses optional Manager UID/GID strings. When both are
// empty, it returns DefaultManagerIdentity(). When either is set, both must be
// strict non-negative base-10 integers.
func ParseManagerIdentity(uidRaw, gidRaw string) (ManagerIdentity, error) {
	uidTrimmed := strings.TrimSpace(uidRaw)
	gidTrimmed := strings.TrimSpace(gidRaw)
	if uidTrimmed == "" && gidTrimmed == "" {
		return DefaultManagerIdentity(), nil
	}
	if uidTrimmed == "" || gidTrimmed == "" {
		return ManagerIdentity{}, fmt.Errorf("%w: both %s and %s must be set together",
			errManagerIdentityInvalid, ManagerUIDEnvironment, ManagerGIDEnvironment)
	}
	uid, err := parseStrictPOSIXID(uidTrimmed)
	if err != nil {
		return ManagerIdentity{}, fmt.Errorf("%w: invalid %s", errManagerIdentityInvalid, ManagerUIDEnvironment)
	}
	gid, err := parseStrictPOSIXID(gidTrimmed)
	if err != nil {
		return ManagerIdentity{}, fmt.Errorf("%w: invalid %s", errManagerIdentityInvalid, ManagerGIDEnvironment)
	}
	id := ManagerIdentity{UID: uid, GID: gid}
	if err := id.Validate(); err != nil {
		return ManagerIdentity{}, err
	}
	return id, nil
}

// ResolveManagerIdentityFromEnv parses CPAMP_BACKFILL_MANAGER_UID and
// CPAMP_BACKFILL_MANAGER_GID from the process environment.
func ResolveManagerIdentityFromEnv() (ManagerIdentity, error) {
	return ParseManagerIdentity(os.Getenv(ManagerUIDEnvironment), os.Getenv(ManagerGIDEnvironment))
}

func parseStrictPOSIXID(raw string) (int, error) {
	if raw == "" {
		return 0, errManagerIdentityInvalid
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, errManagerIdentityInvalid
		}
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value > maxPOSIXID || value > uint64(math.MaxInt) {
		return 0, errManagerIdentityInvalid
	}
	return int(value), nil
}

// peerMatchesPolicy evaluates UDS peer credentials against the configured
// Manager identity. Root (UID 0) is always permitted for launcher readiness
// probes and root-mode Native Manager; non-root peers must match both UID and GID.
func peerMatchesPolicy(pid int32, uid, gid uint32, identity ManagerIdentity) bool {
	if pid <= 0 || identity.Validate() != nil {
		return false
	}
	if uid == 0 {
		return true
	}
	return uid == uint32(identity.UID) && gid == uint32(identity.GID)
}

func socketPermissionsForGID(gid int) (dirMode, sockMode os.FileMode) {
	if gid == 0 {
		return 0o700, 0o600
	}
	return 0o750, 0o660
}

// IsLowerHex64 reports whether raw is a 64-character lowercase hexadecimal string.
func IsLowerHex64(raw string) bool {
	if len(raw) != 64 {
		return false
	}
	for i := range len(raw) {
		ch := raw[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}
