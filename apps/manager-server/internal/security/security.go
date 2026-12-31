package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
)

const encryptedPrefix = "enc:v1:"
const encryptedNonceSize = 12
const encryptedTagSize = 16
const adminKeyPrefix = "cpamp_"
const generatedAdminKeyLength = 32
const generatedSecretAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
const adminHashIterations = 1

func GenerateAdminKey() (string, error) {
	random, err := randomAlnum(generatedAdminKeyLength)
	if err != nil {
		return "", err
	}
	return adminKeyPrefix + random, nil
}

func NewAdminCredential(adminKey string, source string) (model.AdminCredential, error) {
	adminKey = strings.TrimSpace(adminKey)
	if adminKey == "" {
		return model.AdminCredential{}, errors.New("admin key is required")
	}
	salt, err := randomBytes(16)
	if err != nil {
		return model.AdminCredential{}, err
	}
	keyHash, err := hashAdminKey(adminKey, salt, adminHashIterations)
	if err != nil {
		return model.AdminCredential{}, err
	}
	return model.AdminCredential{
		Version:     1,
		Salt:        base64.RawStdEncoding.EncodeToString(salt),
		KeyHash:     base64.RawStdEncoding.EncodeToString(keyHash),
		Iterations:  adminHashIterations,
		CreatedAtMS: time.Now().UnixMilli(),
		Source:      source,
	}, nil
}

// IsValidAdminCredential checks supported stored credential structure without
// deriving a key or claiming possession. Legacy salt sizes and the verifier's
// non-positive iteration fallback remain supported.
func IsValidAdminCredential(credential model.AdminCredential) bool {
	_, _, ok := decodeAdminCredential(credential)
	return ok
}

func decodeAdminCredential(credential model.AdminCredential) ([]byte, []byte, bool) {
	if credential.Version != 1 {
		return nil, nil, false
	}
	salt, err := base64.RawStdEncoding.DecodeString(credential.Salt)
	if err != nil || len(salt) == 0 {
		return nil, nil, false
	}
	want, err := base64.RawStdEncoding.DecodeString(credential.KeyHash)
	if err != nil || len(want) != sha256.Size {
		return nil, nil, false
	}
	return salt, want, true
}

func VerifyAdminKey(credential model.AdminCredential, adminKey string) bool {
	adminKey = strings.TrimSpace(adminKey)
	salt, want, ok := decodeAdminCredential(credential)
	if adminKey == "" || !ok {
		return false
	}
	iterations := credential.Iterations
	if iterations <= 0 {
		iterations = adminHashIterations
	}
	got, err := hashAdminKey(adminKey, salt, iterations)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func ExtractBearerToken(header string) string {
	header = strings.TrimSpace(header)
	const prefix = "Bearer "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

func LoadOrCreateDataKey(rawValue string, keyPath string) ([]byte, bool, error) {
	if strings.TrimSpace(rawValue) != "" {
		key, err := deriveDataKey(rawValue)
		return key, false, err
	}
	keyPath = strings.TrimSpace(keyPath)
	if keyPath == "" {
		return nil, false, errors.New("data key path is required")
	}
	// Read the existing key through a symlink-refusing, regular-file-only open so
	// a link or FIFO placed at data.key cannot redirect the Manager's key read
	// or be chmod'ed through. A missing file falls through to atomic creation.
	if key, ok, err := readStoredDataKeyOnce(keyPath, true); err != nil {
		return nil, false, err
	} else if ok {
		return key, false, nil
	}
	keyDir := filepath.Dir(keyPath)
	_, dirStatErr := os.Lstat(keyDir)
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create data key directory %s: %w", keyDir, err)
	}
	if errors.Is(dirStatErr, os.ErrNotExist) {
		_ = os.Chmod(keyDir, 0o700)
	}
	// Stage the new key in a private temporary file in the same directory and
	// publish it via os.Link so data.key never becomes visible in an empty or
	// partially written state and concurrent startups never overwrite a winner.
	for attempt := range dataKeyCreateAttempts {
		key, err := randomBytes(32)
		if err != nil {
			return nil, false, err
		}
		content := []byte(base64.RawStdEncoding.EncodeToString(key) + "\n")
		published, err := publishNewDataKeyAtomically(keyDir, keyPath, content)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				// Another process won the race; read its key rather than overwrite.
				existing, ok, readErr := readStoredDataKeyOnce(keyPath, false)
				if readErr != nil {
					// On filesystems without hard-link support, the fallback
					// O_CREATE|O_EXCL writer may still be flushing bytes; wait
					// briefly before failing closed.
					if errors.Is(readErr, errEmptyDataKey) && attempt+1 < dataKeyCreateAttempts {
						time.Sleep(5 * time.Millisecond)
						continue
					}
					return nil, false, readErr
				}
				if ok {
					return existing, false, nil
				}
				continue
			}
			return nil, false, fmt.Errorf("write data key %s: %w", keyPath, err)
		}
		if published {
			return key, true, nil
		}
	}
	return nil, false, fmt.Errorf("create data key %s: concurrent creation did not settle", keyPath)
}

func publishNewDataKeyAtomically(keyDir, keyPath string, content []byte) (bool, error) {
	tmp, err := os.CreateTemp(keyDir, ".data.key.tmp-*")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := finishNewDataKeyFile(tmp, content); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Link(tmpPath, keyPath); err == nil {
		return true, nil
	} else if errors.Is(err, os.ErrExist) {
		return false, err
	}

	// Fallback for filesystems that do not support hard links: exclusive create
	// with O_NOFOLLOW still prevents symlink traversal and overwrites.
	f, err := createDataKeyExclusive(keyPath)
	if err != nil {
		return false, err
	}
	if err := finishNewDataKeyFile(f, content); err != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return false, err
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	return true, nil
}

var errEmptyDataKey = errors.New("data key is empty")

// LoadExistingDataKey resolves the Manager data key without ever creating one on
// disk. Read-only inspection and upgrade verification use it so a missing or
// concurrently removed key file fails closed instead of minting a new key.
func LoadExistingDataKey(rawValue string, keyPath string) ([]byte, error) {
	if strings.TrimSpace(rawValue) != "" {
		return deriveDataKey(rawValue)
	}
	keyPath = strings.TrimSpace(keyPath)
	if keyPath == "" {
		return nil, errors.New("data key path is required")
	}
	key, ok, err := readStoredDataKeyOnce(keyPath, false)
	if err != nil {
		return nil, fmt.Errorf("read data key %s: %w", keyPath, err)
	}
	if !ok {
		return nil, fmt.Errorf("read data key %s: %w", keyPath, os.ErrNotExist)
	}
	return key, nil
}

// dataKeyCreateAttempts bounds the exclusive-create retry when concurrent
// startups race on the same missing data.key path.
const dataKeyCreateAttempts = 8

// readStoredDataKeyOnce opens keyPath without following symlinks, confirms the
// opened descriptor is a regular file whose identity matches the lstat result,
// parses the stored key and, when tightenMode is true (LoadOrCreateDataKey),
// tightens permissions on the open descriptor. It reports ok=false when the
// path does not exist so callers can create it atomically.
func readStoredDataKeyOnce(keyPath string, tightenMode bool) ([]byte, bool, error) {
	linkInfo, err := os.Lstat(keyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if linkInfo.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("data key path must not be a symlink")
	}
	if !linkInfo.Mode().IsRegular() {
		return nil, false, errors.New("data key path must be a regular file")
	}
	f, err := openDataKeyNoFollow(keyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	fileInfo, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fileInfo.Mode().IsRegular() {
		return nil, false, errors.New("data key path must be a regular file")
	}
	if !os.SameFile(linkInfo, fileInfo) {
		// The path was swapped between lstat and open; refuse rather than trust
		// a key file the caller did not observe.
		return nil, false, errors.New("data key path changed while opening")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	key, err := parseStoredDataKey(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, false, err
	}
	if tightenMode {
		if err := f.Chmod(0o600); err != nil {
			return nil, false, fmt.Errorf("chmod data key: %w", err)
		}
	}
	return key, true, nil
}

type Protector struct {
	key []byte
}

func NewProtector(key []byte) (*Protector, error) {
	if len(key) == 0 {
		return nil, errors.New("data key is required")
	}
	derived, err := hkdf.Key(sha256.New, key, []byte("cpa-manager-plus"), "settings-secrets-v1", 32)
	if err != nil {
		return nil, err
	}
	return &Protector{key: derived}, nil
}

// ProtectString encrypts a non-empty plaintext domain value. It always
// encrypts, even when the plaintext happens to start with the encrypted-value
// prefix, so a real CPA Management Key whose value coincidentally resembles a
// ciphertext envelope cannot be persisted as plaintext.
func (p *Protector) ProtectString(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return value, nil
	}
	nonce, err := randomBytes(12)
	if err != nil {
		return "", err
	}
	aead, err := p.aead()
	if err != nil {
		return "", err
	}
	ciphertext := aead.Seal(nil, nonce, []byte(value), []byte("settings-secret"))
	return encryptedPrefix +
		base64.RawStdEncoding.EncodeToString(nonce) + ":" +
		base64.RawStdEncoding.EncodeToString(ciphertext), nil
}

// UnprotectString decrypts a persisted encrypted envelope. Values that are not
// structurally valid envelopes (including empty values and legacy plaintext
// domain values from older releases) are returned as-is so reads from an
// unencrypted historical database keep working while migration re-encrypts them.
// A structurally valid envelope that fails authenticated decryption always
// returns an error so wrong data keys or corrupted ciphertext fail closed
// rather than being mistaken for plaintext.
func (p *Protector) UnprotectString(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return value, nil
	}
	if !IsValidProtectedEnvelope(value) {
		return value, nil
	}
	payload := strings.TrimPrefix(value, encryptedPrefix)
	parts := strings.Split(payload, ":")
	nonce, err := base64.RawStdEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	aead, err := p.aead()
	if err != nil {
		return "", err
	}
	plaintext, err := aead.Open(nil, nonce, ciphertext, []byte("settings-secret"))
	if err != nil {
		return "", errors.New("decrypt secret: invalid data key or corrupted ciphertext")
	}
	return string(plaintext), nil
}

// IsProtected reports whether value has the complete encrypted envelope shape.
// A prefix alone is not enough: legacy plaintext values may legitimately start
// with enc:v1:, and treating them as ciphertext would either leak them at rest
// or make them unreadable on the next load.
func IsProtected(value string) bool {
	return IsValidProtectedEnvelope(value)
}

// IsValidProtectedEnvelope reports whether value has the full structural shape
// of an encrypted envelope: the enc:v1: prefix followed by exactly two
// non-empty base64.RawStdEncoding segments separated by a colon, with the
// nonce and ciphertext lengths required by the AES-GCM format. It performs no
// decryption, so a structurally valid envelope with the wrong data key still
// returns true and must be rejected by UnprotectString/MigrateLegacyValue.
func IsValidProtectedEnvelope(value string) bool {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, encryptedPrefix) {
		return false
	}
	payload := strings.TrimPrefix(value, encryptedPrefix)
	parts := strings.Split(payload, ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	nonce, err := base64.RawStdEncoding.DecodeString(parts[0])
	if err != nil || len(nonce) != encryptedNonceSize {
		return false
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil || len(ciphertext) < encryptedTagSize {
		return false
	}
	return true
}

// MigrateLegacyValue is the storage-boundary helper used when reading a
// persisted setting that may be either a legacy plaintext domain value or a
// real encrypted envelope. It distinguishes the two without ever treating a
// broken envelope as plaintext:
//
//   - An empty value stays empty.
//   - A value that is not a structurally valid envelope is legacy plaintext and
//     is re-encrypted so the caller can persist a real ciphertext.
//   - A structurally valid envelope is authenticated and returned as its
//     decrypted plaintext so the caller can use (and, if needed, re-save) it.
//   - A structurally valid envelope that fails authenticated decryption
//     (wrong data key or corrupted ciphertext) returns an error so callers
//     fail closed rather than silently accepting plaintext.
func MigrateLegacyValue(p *Protector, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return value, nil
	}
	if !IsValidProtectedEnvelope(value) {
		return p.ProtectString(value)
	}
	return p.UnprotectString(value)
}

func (p *Protector) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(p.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func hashAdminKey(adminKey string, salt []byte, iterations int) ([]byte, error) {
	if iterations <= 1 {
		mac := hmac.New(sha256.New, salt)
		_, _ = mac.Write([]byte(adminKey))
		return mac.Sum(nil), nil
	}
	return pbkdf2.Key(sha256.New, adminKey, salt, iterations, 32)
}

func deriveDataKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("data key is required")
	}
	if key, err := parseStoredDataKey(value); err == nil {
		return key, nil
	}
	return hkdf.Key(sha256.New, []byte(value), []byte("cpa-manager-plus"), "data-key-v1", 32)
}

func parseStoredDataKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errEmptyDataKey
	}
	if key, err := base64.RawStdEncoding.DecodeString(value); err == nil && len(key) == 32 {
		return key, nil
	}
	if key, err := base64.StdEncoding.DecodeString(value); err == nil && len(key) == 32 {
		return key, nil
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(value); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	if len([]byte(value)) == 32 {
		return []byte(value), nil
	}
	return nil, errors.New("data key must be 32 bytes or base64-encoded 32 bytes")
}

func randomBytes(size int) ([]byte, error) {
	out := make([]byte, size)
	if _, err := rand.Read(out); err != nil {
		return nil, err
	}
	return out, nil
}

func randomAlnum(length int) (string, error) {
	if length <= 0 {
		return "", errors.New("random alphanumeric length must be positive")
	}
	out := make([]byte, length)
	buf := make([]byte, length*2)
	limit := byte(len(generatedSecretAlphabet) * (256 / len(generatedSecretAlphabet)))
	for i := 0; i < length; {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b >= limit {
				continue
			}
			out[i] = generatedSecretAlphabet[int(b)%len(generatedSecretAlphabet)]
			i++
			if i == length {
				break
			}
		}
	}
	return string(out), nil
}

func EqualHMAC(left string, right string) bool {
	return hmac.Equal([]byte(left), []byte(right))
}
