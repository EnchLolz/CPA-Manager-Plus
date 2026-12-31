package credentiallineage

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpaauthfiles"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usageidentity"
)

type CredentialKind string

const (
	CredentialKindOAuthFile     CredentialKind = "oauth_file"
	CredentialKindPluginVirtual CredentialKind = "plugin_virtual"
)

func (k CredentialKind) IsValid() bool {
	return k == CredentialKindOAuthFile || k == CredentialKindPluginVirtual
}

type ProvenanceKind string

const (
	ProvenanceUpgradeVerified   ProvenanceKind = "upgrade_verified"
	ProvenanceOperatorConfirmed ProvenanceKind = "operator_confirmed"
	ProvenanceHistoryAuto       ProvenanceKind = "history_auto"
	ProvenanceHistoryManual     ProvenanceKind = "history_manual"
)

func (k ProvenanceKind) IsValid() bool {
	return k == ProvenanceUpgradeVerified || k == ProvenanceOperatorConfirmed ||
		k == ProvenanceHistoryAuto || k == ProvenanceHistoryManual
}

type LinkStatus string

const (
	LinkStatusActive  LinkStatus = "active"
	LinkStatusRevoked LinkStatus = "revoked"
)

func (s LinkStatus) IsValid() bool {
	return s == LinkStatusActive || s == LinkStatusRevoked
}

const (
	InventoryCaptureSchemaVersion = 1
	MaxCaptureFileBytes           = 16 << 20

	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceNone   = "none"
)

var (
	ErrInvalidLineage      = errors.New("invalid credential lineage")
	ErrSelfLink            = errors.New("credential lineage cannot link a credential locator to itself")
	ErrLineageCycle        = errors.New("credential lineage would create a cycle")
	ErrLineageConflict     = errors.New("credential lineage conflicts with an existing active lineage link")
	ErrLineageAmbiguous    = errors.New("credential lineage resolution is ambiguous")
	ErrLineageNotFound     = errors.New("credential lineage link not found")
	ErrCandidateIneligible = errors.New("credential lineage candidate is not eligible for confirmation")
)

// NormalizeProvider normalizes provider identifiers consistently with cpaauthfiles
// and usageidentity.
func NormalizeProvider(value string) string {
	provider := strings.ToLower(strings.TrimSpace(value))
	provider = strings.ReplaceAll(provider, "_", "-")
	switch provider {
	case "x-ai", "grok":
		return "xai"
	default:
		return provider
	}
}

type InventoryObservation struct {
	ID                  int64          `json:"id,omitempty"`
	CaptureID           string         `json:"captureId,omitempty"`
	UpgradeOperationID  int64          `json:"upgradeOperationId,omitempty"`
	SourceBaseURL       string         `json:"sourceBaseUrl,omitempty"`
	SourceAuthID        string         `json:"sourceAuthId"`
	AuthIndex           string         `json:"authIndex"`
	Provider            string         `json:"provider"`
	PhysicalName        string         `json:"physicalName"`
	BackingSourceName   string         `json:"backingSourceName,omitempty"`
	AccountSnapshot     string         `json:"accountSnapshot,omitempty"`
	AccountIDSnapshot   string         `json:"accountIdSnapshot,omitempty"`
	ProjectIDSnapshot   string         `json:"projectIdSnapshot,omitempty"`
	MemberDiscriminator string         `json:"memberDiscriminator,omitempty"`
	CredentialKind      CredentialKind `json:"credentialKind"`
	RuntimeOnly         bool           `json:"runtimeOnly,omitempty"`
	FileBackedProven    bool           `json:"fileBackedProven,omitempty"`
	FileSizeBytes       int64          `json:"fileSizeBytes,omitempty"`
	FileModTimeMS       int64          `json:"fileModTimeMs,omitempty"`
	CapturedAtMS        int64          `json:"capturedAtMs"`
}

func (o InventoryObservation) Normalize() InventoryObservation {
	out := o
	out.CaptureID = strings.TrimSpace(out.CaptureID)
	out.SourceBaseURL = sanitizeBaseURL(out.SourceBaseURL)
	out.SourceAuthID = strings.TrimSpace(out.SourceAuthID)
	out.AuthIndex = strings.ToLower(strings.TrimSpace(out.AuthIndex))
	out.Provider = NormalizeProvider(out.Provider)
	out.PhysicalName = strings.TrimSpace(out.PhysicalName)
	out.AccountSnapshot = strings.TrimSpace(out.AccountSnapshot)
	out.AccountIDSnapshot = strings.TrimSpace(out.AccountIDSnapshot)
	out.ProjectIDSnapshot = usageidentity.ProjectIDSnapshot(out.Provider, strings.TrimSpace(out.ProjectIDSnapshot))
	out.MemberDiscriminator = strings.TrimSpace(out.MemberDiscriminator)
	kind := CredentialKind(strings.TrimSpace(string(out.CredentialKind)))
	if kind == "" {
		if out.RuntimeOnly {
			kind = CredentialKindPluginVirtual
		} else {
			kind = CredentialKindOAuthFile
		}
	}
	out.CredentialKind = kind
	if out.CredentialKind == CredentialKindPluginVirtual {
		out.RuntimeOnly = true
	}
	return out
}

func (o InventoryObservation) Validate() error {
	n := o.Normalize()
	if !validObservationText(o) || !validObservationText(n) {
		return fmt.Errorf("%w: unsafe or oversized observation field", ErrInvalidLineage)
	}
	if n.Provider == "" {
		return fmt.Errorf("%w: provider is required", ErrInvalidLineage)
	}
	if n.AuthIndex == "" {
		return fmt.Errorf("%w: auth_index is required", ErrInvalidLineage)
	}
	if n.PhysicalName == "" {
		return fmt.Errorf("%w: physical_name is required", ErrInvalidLineage)
	}
	if !n.CredentialKind.IsValid() {
		return fmt.Errorf("%w: invalid credential_kind", ErrInvalidLineage)
	}
	if n.CapturedAtMS < 0 || n.FileModTimeMS < 0 {
		return fmt.Errorf("%w: observation timestamps cannot be negative", ErrInvalidLineage)
	}
	if n.FileSizeBytes < 0 {
		return fmt.Errorf("%w: observation file size cannot be negative", ErrInvalidLineage)
	}
	return nil
}

type InventoryCapture struct {
	CaptureID          string                 `json:"captureId"`
	UpgradeOperationID int64                  `json:"upgradeOperationId"`
	SourceBaseURL      string                 `json:"sourceBaseUrl,omitempty"`
	CapturedAtMS       int64                  `json:"capturedAtMs"`
	Items              []InventoryObservation `json:"items"`
}

func (c InventoryCapture) Normalize() InventoryCapture {
	out := c
	out.CaptureID = strings.TrimSpace(out.CaptureID)
	out.SourceBaseURL = sanitizeBaseURL(out.SourceBaseURL)
	items := make([]InventoryObservation, 0, len(out.Items))
	for _, item := range out.Items {
		norm := item.Normalize()
		if norm.CaptureID == "" {
			norm.CaptureID = out.CaptureID
		}
		if norm.UpgradeOperationID == 0 && out.UpgradeOperationID > 0 {
			norm.UpgradeOperationID = out.UpgradeOperationID
		}
		if norm.SourceBaseURL == "" {
			norm.SourceBaseURL = out.SourceBaseURL
		}
		if norm.CapturedAtMS == 0 && out.CapturedAtMS > 0 {
			norm.CapturedAtMS = out.CapturedAtMS
		}
		items = append(items, norm)
	}
	sortObservations(items)
	out.Items = items
	return out
}

func (c InventoryCapture) Validate() error {
	n := c.Normalize()
	if (c.CaptureID != "" && !ValidateCaptureID(c.CaptureID)) || !ValidateBaseURLText(c.SourceBaseURL) {
		return fmt.Errorf("%w: unsafe or oversized capture header", ErrInvalidLineage)
	}
	for i, item := range c.Items {
		if err := item.Validate(); err != nil {
			return fmt.Errorf("item[%d]: %w", i, err)
		}
	}
	if n.CaptureID == "" {
		return fmt.Errorf("%w: capture_id is required", ErrInvalidLineage)
	}
	if n.UpgradeOperationID < 0 {
		return fmt.Errorf("%w: upgrade_operation_id cannot be negative", ErrInvalidLineage)
	}
	if n.CapturedAtMS <= 0 {
		return fmt.Errorf("%w: captured_at_ms must be positive", ErrInvalidLineage)
	}
	for i, item := range n.Items {
		if item.CaptureID != n.CaptureID || item.UpgradeOperationID != n.UpgradeOperationID ||
			item.SourceBaseURL != n.SourceBaseURL || item.CapturedAtMS != n.CapturedAtMS {
			return fmt.Errorf("%w: item[%d] disagrees with capture header", ErrInvalidLineage, i)
		}
	}
	return nil
}

// InventoryCaptureFile is the serialized non-secret pre-stop capture format
// written during live 1.x capture and verified with its SHA-256 digest on load.
type InventoryCaptureFile struct {
	SchemaVersion      int                    `json:"schema_version"`
	CaptureID          string                 `json:"capture_id"`
	UpgradeOperationID int64                  `json:"upgrade_operation_id,omitempty"`
	CapturedAtMS       int64                  `json:"captured_at_ms"`
	SourceBaseURL      string                 `json:"source_base_url,omitempty"`
	Items              []InventoryObservation `json:"items"`
	SHA256             string                 `json:"sha256"`
}

type inventoryCaptureDigestPayload struct {
	SchemaVersion      int                    `json:"schema_version"`
	CaptureID          string                 `json:"capture_id"`
	UpgradeOperationID int64                  `json:"upgrade_operation_id,omitempty"`
	CapturedAtMS       int64                  `json:"captured_at_ms"`
	SourceBaseURL      string                 `json:"source_base_url,omitempty"`
	Items              []InventoryObservation `json:"items"`
}

func BuildInventoryCaptureFile(capture InventoryCapture) (InventoryCaptureFile, error) {
	if err := capture.Validate(); err != nil {
		return InventoryCaptureFile{}, err
	}
	norm := capture.Normalize()
	file := InventoryCaptureFile{
		SchemaVersion:      InventoryCaptureSchemaVersion,
		CaptureID:          norm.CaptureID,
		UpgradeOperationID: norm.UpgradeOperationID,
		CapturedAtMS:       norm.CapturedAtMS,
		SourceBaseURL:      norm.SourceBaseURL,
		Items:              norm.Items,
	}
	digest, err := computeCaptureFileDigest(file)
	if err != nil {
		return InventoryCaptureFile{}, err
	}
	file.SHA256 = digest
	return file, nil
}

func MarshalInventoryCaptureFile(capture InventoryCapture) ([]byte, error) {
	file, err := BuildInventoryCaptureFile(capture)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(file, "", "  ")
}

func ParseInventoryCaptureFile(data []byte) (InventoryCapture, error) {
	if len(data) > MaxCaptureFileBytes {
		return InventoryCapture{}, fmt.Errorf("%w: capture file exceeds %d bytes", ErrInvalidLineage, MaxCaptureFileBytes)
	}
	var file InventoryCaptureFile
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil || dec.Decode(new(any)) != io.EOF {
		return InventoryCapture{}, fmt.Errorf("%w: invalid capture JSON", ErrInvalidLineage)
	}
	if file.SchemaVersion != InventoryCaptureSchemaVersion {
		return InventoryCapture{}, fmt.Errorf("%w: unsupported capture schema_version %d", ErrInvalidLineage, file.SchemaVersion)
	}
	sum := strings.ToLower(strings.TrimSpace(file.SHA256))
	if len(sum) != 64 {
		return InventoryCapture{}, fmt.Errorf("%w: capture file sha256 is missing or malformed", ErrInvalidLineage)
	}
	expected, err := computeCaptureFileDigest(file)
	if err != nil {
		return InventoryCapture{}, err
	}
	if subtle.ConstantTimeCompare([]byte(sum), []byte(expected)) != 1 {
		return InventoryCapture{}, fmt.Errorf("%w: capture file integrity digest mismatch", ErrInvalidLineage)
	}
	capture := InventoryCapture{
		CaptureID:          file.CaptureID,
		UpgradeOperationID: file.UpgradeOperationID,
		SourceBaseURL:      file.SourceBaseURL,
		CapturedAtMS:       file.CapturedAtMS,
		Items:              file.Items,
	}
	if err := capture.Validate(); err != nil {
		return InventoryCapture{}, err
	}
	return capture.Normalize(), nil
}

func ReadInventoryCaptureFile(path string) (InventoryCapture, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return InventoryCapture{}, err
	}
	parent, name, err := openCaptureParent(abs, false)
	if err != nil {
		return InventoryCapture{}, err
	}
	defer parent.Close()
	f, err := openCaptureNoFollow(parent, name)
	if err != nil {
		return InventoryCapture{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return InventoryCapture{}, err
	}
	return readCapture(f, info)
}

func readCapture(f *os.File, info os.FileInfo) (InventoryCapture, error) {
	if !info.Mode().IsRegular() {
		return InventoryCapture{}, fmt.Errorf("%w: capture input is not a regular file", ErrInvalidLineage)
	}
	if info.Size() > MaxCaptureFileBytes {
		return InventoryCapture{}, fmt.Errorf("%w: capture file exceeds %d bytes", ErrInvalidLineage, MaxCaptureFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxCaptureFileBytes+1))
	if err != nil {
		return InventoryCapture{}, err
	}
	if len(data) > MaxCaptureFileBytes {
		return InventoryCapture{}, fmt.Errorf("%w: capture file exceeds %d bytes", ErrInvalidLineage, MaxCaptureFileBytes)
	}
	return ParseInventoryCaptureFile(data)
}

func computeCaptureFileDigest(file InventoryCaptureFile) (string, error) {
	items := file.Items
	if items == nil {
		items = []InventoryObservation{}
	}
	payload := inventoryCaptureDigestPayload{
		SchemaVersion:      file.SchemaVersion,
		CaptureID:          file.CaptureID,
		UpgradeOperationID: file.UpgradeOperationID,
		CapturedAtMS:       file.CapturedAtMS,
		SourceBaseURL:      file.SourceBaseURL,
		Items:              items,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("%w: encode capture digest payload: %v", ErrInvalidLineage, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

type LineageLink struct {
	ID                           int64          `json:"id,omitempty"`
	LineageKey                   string         `json:"lineageKey"`
	Provider                     string         `json:"provider"`
	CredentialKind               CredentialKind `json:"credentialKind"`
	OldAuthIndex                 string         `json:"oldAuthIndex"`
	OldFileName                  string         `json:"oldFileName"`
	OldSourceAuthID              string         `json:"oldSourceAuthId,omitempty"`
	NewAuthIndex                 string         `json:"newAuthIndex"`
	NewFileName                  string         `json:"newFileName"`
	NewSourceAuthID              string         `json:"newSourceAuthId,omitempty"`
	MemberDiscriminator          string         `json:"memberDiscriminator,omitempty"`
	AccountSnapshot              string         `json:"accountSnapshot,omitempty"`
	AccountIDSnapshot            string         `json:"accountIdSnapshot,omitempty"`
	ProjectIDSnapshot            string         `json:"projectIdSnapshot,omitempty"`
	ProvenanceKind               ProvenanceKind `json:"provenanceKind"`
	UpgradeOperationID           int64          `json:"upgradeOperationId,omitempty"`
	UpgradeAttempt               string         `json:"upgradeAttempt,omitempty"`
	DestinationRuntimeGeneration string         `json:"destinationRuntimeGeneration,omitempty"`
	SourceCaptureID              string         `json:"sourceCaptureId,omitempty"`
	SourceDigest                 string         `json:"sourceDigest,omitempty"`
	ValidFromMS                  int64          `json:"validFromMs,omitempty"`
	ValidUntilMS                 int64          `json:"validUntilMs,omitempty"`
	EvidenceSummary              string         `json:"evidenceSummary,omitempty"`
	Status                       LinkStatus     `json:"status"`
	CreatedAtMS                  int64          `json:"createdAtMs"`
	UpdatedAtMS                  int64          `json:"updatedAtMs"`
	RevokedAtMS                  *int64         `json:"revokedAtMs,omitempty"`
	RevokeReason                 string         `json:"revokeReason,omitempty"`
}

func (l LineageLink) Normalize() LineageLink {
	out := l
	out.Provider = NormalizeProvider(out.Provider)
	out.CredentialKind = CredentialKind(strings.TrimSpace(string(out.CredentialKind)))
	out.OldAuthIndex = strings.ToLower(strings.TrimSpace(out.OldAuthIndex))
	out.OldFileName = strings.TrimSpace(out.OldFileName)
	out.OldSourceAuthID = strings.TrimSpace(out.OldSourceAuthID)
	out.NewAuthIndex = strings.ToLower(strings.TrimSpace(out.NewAuthIndex))
	out.NewFileName = strings.TrimSpace(out.NewFileName)
	out.NewSourceAuthID = strings.TrimSpace(out.NewSourceAuthID)
	out.MemberDiscriminator = strings.TrimSpace(out.MemberDiscriminator)
	out.AccountSnapshot = strings.TrimSpace(out.AccountSnapshot)
	out.AccountIDSnapshot = strings.TrimSpace(out.AccountIDSnapshot)
	out.ProjectIDSnapshot = usageidentity.ProjectIDSnapshot(out.Provider, strings.TrimSpace(out.ProjectIDSnapshot))
	out.ProvenanceKind = ProvenanceKind(strings.TrimSpace(string(out.ProvenanceKind)))
	out.UpgradeAttempt = strings.TrimSpace(out.UpgradeAttempt)
	out.DestinationRuntimeGeneration = strings.TrimSpace(out.DestinationRuntimeGeneration)
	out.SourceCaptureID = strings.TrimSpace(out.SourceCaptureID)
	out.SourceDigest = strings.TrimSpace(out.SourceDigest)
	out.EvidenceSummary = strings.TrimSpace(out.EvidenceSummary)
	out.Status = LinkStatus(strings.TrimSpace(string(out.Status)))
	if out.Status == "" {
		out.Status = LinkStatusActive
	}
	out.RevokeReason = strings.TrimSpace(out.RevokeReason)
	if out.Status == LinkStatusActive {
		out.RevokedAtMS = nil
		out.RevokeReason = ""
	}
	out.LineageKey = out.ComputeLineageKey()
	return out
}

// ComputeLineageKey hashes the normalized graph endpoints and credential kind.
// Source auth IDs describe evidence for the edge, not graph node identity.
func (l LineageLink) ComputeLineageKey() string {
	provider := NormalizeProvider(l.Provider)
	kind := strings.TrimSpace(string(l.CredentialKind))
	oldIdx := strings.ToLower(strings.TrimSpace(l.OldAuthIndex))
	oldFile := strings.TrimSpace(l.OldFileName)
	newIdx := strings.ToLower(strings.TrimSpace(l.NewAuthIndex))
	newFile := strings.TrimSpace(l.NewFileName)
	member := strings.TrimSpace(l.MemberDiscriminator)

	h := sha256.New()
	writeLenPrefixedField(h, "cred-lineage:v1")
	writeLenPrefixedField(h, provider)
	writeLenPrefixedField(h, kind)
	writeLenPrefixedField(h, oldIdx)
	writeLenPrefixedField(h, oldFile)
	writeLenPrefixedField(h, newIdx)
	writeLenPrefixedField(h, newFile)
	writeLenPrefixedField(h, member)
	return hex.EncodeToString(h.Sum(nil))
}

func (l LineageLink) Validate() error {
	n := l.Normalize()
	if !validLinkText(l) || !validLinkText(n) {
		return fmt.Errorf("%w: unsafe or oversized lineage link field", ErrInvalidLineage)
	}
	if n.Provider == "" {
		return fmt.Errorf("%w: provider is required", ErrInvalidLineage)
	}
	if !n.CredentialKind.IsValid() {
		return fmt.Errorf("%w: invalid credential_kind", ErrInvalidLineage)
	}
	if n.OldAuthIndex == "" || n.OldFileName == "" {
		return fmt.Errorf("%w: old_auth_index and old_file_name are required", ErrInvalidLineage)
	}
	if n.NewAuthIndex == "" || n.NewFileName == "" {
		return fmt.Errorf("%w: new_auth_index and new_file_name are required", ErrInvalidLineage)
	}
	if n.OldAuthIndex == n.NewAuthIndex && n.OldFileName == n.NewFileName {
		return ErrSelfLink
	}
	if !n.ProvenanceKind.IsValid() {
		return fmt.Errorf("%w: invalid provenance_kind", ErrInvalidLineage)
	}
	if !n.Status.IsValid() {
		return fmt.Errorf("%w: invalid status", ErrInvalidLineage)
	}
	if n.UpgradeOperationID < 0 {
		return fmt.Errorf("%w: upgrade_operation_id cannot be negative", ErrInvalidLineage)
	}
	if n.ValidFromMS < 0 || n.ValidUntilMS < 0 {
		return fmt.Errorf("%w: valid_from_ms and valid_until_ms cannot be negative", ErrInvalidLineage)
	}
	if n.ValidUntilMS > 0 && n.ValidFromMS > n.ValidUntilMS {
		return fmt.Errorf("%w: valid_from_ms (%d) exceeds valid_until_ms (%d)", ErrInvalidLineage, n.ValidFromMS, n.ValidUntilMS)
	}
	if n.RevokedAtMS != nil && *n.RevokedAtMS < 0 {
		return fmt.Errorf("%w: revoked_at_ms cannot be negative", ErrInvalidLineage)
	}
	return nil
}

type SettledImportReceipt struct {
	ItemKey               string `json:"itemKey,omitempty"`
	FileName              string `json:"fileName"`
	Provider              string `json:"provider,omitempty"`
	Outcome               string `json:"outcome"`
	SourceSHA256          string `json:"sourceSha256,omitempty"`
	Refreshed             bool   `json:"refreshed,omitempty"`
	RefreshTokenRotated   bool   `json:"refreshTokenRotated,omitempty"`
	UpdatedAtMS           int64  `json:"updatedAtMs,omitempty"`
	ExpectedProvider      string `json:"-"`
	ExpectedEmail         string `json:"-"`
	ExpectedAccountID     string `json:"-"`
	ExpectedProjectID     string `json:"-"`
	ExpectedFileSizeBytes int64  `json:"-"`
	ExpectedFileModTimeMS int64  `json:"-"`
}

type ReconcileUpgradeRequest struct {
	UpgradeOperationID           int64                  `json:"upgradeOperationId"`
	UpgradeAttempt               string                 `json:"upgradeAttempt,omitempty"`
	DestinationRuntimeGeneration string                 `json:"destinationRuntimeGeneration,omitempty"`
	SourceCaptureID              string                 `json:"sourceCaptureId,omitempty"`
	SourceInventory              []InventoryObservation `json:"sourceInventory"`
	SettledReceipts              []SettledImportReceipt `json:"settledReceipts"`
	DestinationInventory         []InventoryObservation `json:"destinationInventory"`
	SourceCapture                *InventoryCapture      `json:"sourceCapture,omitempty"`
	BlockedSourceFiles           map[string]string      `json:"blockedSourceFiles,omitempty"`
	BlockedDestinationFiles      map[string]string      `json:"blockedDestinationFiles,omitempty"`
	// False or omitted uses the strict default; it is not an opt-out.
	RequireNonEmptyReceiptDigest bool `json:"requireNonEmptyReceiptDigest,omitempty"`
}

type UnresolvedLineageItem struct {
	Provider            string         `json:"provider,omitempty"`
	FileName            string         `json:"fileName,omitempty"`
	SourceAuthID        string         `json:"sourceAuthId,omitempty"`
	OldAuthIndex        string         `json:"oldAuthIndex,omitempty"`
	NewAuthIndex        string         `json:"newAuthIndex,omitempty"`
	MemberDiscriminator string         `json:"memberDiscriminator,omitempty"`
	CredentialKind      CredentialKind `json:"credentialKind,omitempty"`
	Reason              string         `json:"reason"`
	Detail              string         `json:"detail,omitempty"`
}

type ReconcileUpgradeReport struct {
	Status                string                  `json:"status"`
	SourceCaptureID       string                  `json:"sourceCaptureId,omitempty"`
	CreatedCount          int                     `json:"createdCount"`
	UpdatedCount          int                     `json:"updatedCount"`
	PreservedRevokedCount int                     `json:"preservedRevokedCount"`
	UnchangedCount        int                     `json:"unchangedCount"`
	UnresolvedCount       int                     `json:"unresolvedCount"`
	Links                 []LineageLink           `json:"links,omitempty"`
	Unresolved            []UnresolvedLineageItem `json:"unresolved,omitempty"`
}

type DiscoveryOptions struct {
	Provider     string `json:"provider,omitempty"`
	FileName     string `json:"fileName,omitempty"`
	NewAuthIndex string `json:"newAuthIndex,omitempty"`
	NewFileName  string `json:"newFileName,omitempty"`
	OnlyEligible bool   `json:"onlyEligible,omitempty"`
}

type DiscoveryCandidate struct {
	Provider                     string         `json:"provider"`
	CredentialKind               CredentialKind `json:"credentialKind"`
	OldAuthIndex                 string         `json:"oldAuthIndex"`
	OldFileName                  string         `json:"oldFileName"`
	OldSourceAuthID              string         `json:"oldSourceAuthId,omitempty"`
	NewAuthIndex                 string         `json:"newAuthIndex"`
	NewFileName                  string         `json:"newFileName"`
	NewSourceAuthID              string         `json:"newSourceAuthId,omitempty"`
	MemberDiscriminator          string         `json:"memberDiscriminator,omitempty"`
	AccountSnapshot              string         `json:"accountSnapshot,omitempty"`
	OldAccountSnapshot           string         `json:"oldAccountSnapshot,omitempty"`
	NewAccountSnapshot           string         `json:"newAccountSnapshot,omitempty"`
	AccountIDSnapshot            string         `json:"accountIdSnapshot,omitempty"`
	ProjectIDSnapshot            string         `json:"projectIdSnapshot,omitempty"`
	OldEventCount                int64          `json:"oldEventCount"`
	OldFirstSeenMS               int64          `json:"oldFirstSeenMs"`
	OldLastSeenMS                int64          `json:"oldLastSeenMs"`
	NewEventCount                int64          `json:"newEventCount"`
	NewFirstSeenMS               int64          `json:"newFirstSeenMs,omitempty"`
	NewLastSeenMS                int64          `json:"newLastSeenMs,omitempty"`
	BindingFirstSeenMS           int64          `json:"bindingFirstSeenMs,omitempty"`
	DestinationRuntimeGeneration string         `json:"destinationRuntimeGeneration,omitempty"`
	Confidence                   string         `json:"confidence"`
	Eligible                     bool           `json:"eligible"`
	AlreadyLinked                bool           `json:"alreadyLinked"`
	ExistingLineageKey           string         `json:"existingLineageKey,omitempty"`
	BlockReasons                 []string       `json:"blockReasons,omitempty"`
	Warnings                     []string       `json:"warnings,omitempty"`
	EvidenceSummary              string         `json:"evidenceSummary,omitempty"`
}

type ConfirmLinkRequest struct {
	Provider        string `json:"provider"`
	OldAuthIndex    string `json:"oldAuthIndex"`
	OldFileName     string `json:"oldFileName"`
	NewAuthIndex    string `json:"newAuthIndex"`
	NewFileName     string `json:"newFileName"`
	Reason          string `json:"reason,omitempty"`
	EvidenceSummary string `json:"evidenceSummary,omitempty"`
}

type ConfirmAllReport struct {
	ScannedCount   int                  `json:"scannedCount"`
	EligibleCount  int                  `json:"eligibleCount"`
	ConfirmedCount int                  `json:"confirmedCount"`
	SkippedCount   int                  `json:"skippedCount"`
	FailedCount    int                  `json:"failedCount"`
	Links          []LineageLink        `json:"links,omitempty"`
	Skipped        []DiscoveryCandidate `json:"skipped,omitempty"`
}

type ListFilter struct {
	Provider           string         `json:"provider,omitempty"`
	Status             LinkStatus     `json:"status,omitempty"`
	ProvenanceKind     ProvenanceKind `json:"provenanceKind,omitempty"`
	FileName           string         `json:"fileName,omitempty"`
	AuthIndex          string         `json:"authIndex,omitempty"`
	UpgradeOperationID int64          `json:"upgradeOperationId,omitempty"`
	Limit              int            `json:"limit,omitempty"`
}

type ExtractionStatus uint8

const (
	BlockedInvalid ExtractionStatus = iota
	Extracted
	SkippedConfigAPIKey
)

// ExtractObservationFromAuthFile extracts only non-secret inventory fields.
func ExtractObservationFromAuthFile(file cpaauthfiles.File, capturedAtMS int64) (InventoryObservation, bool) {
	obs, status := ExtractObservationDetailed(file, capturedAtMS)
	return obs, status == Extracted
}

// ExtractObservationDetailed distinguishes unsupported config-only rows from
// invalid observations whose siblings cannot safely be matched in isolation.
// Even a blocked row returns its locator so callers can block the whole file.
func ExtractObservationDetailed(file cpaauthfiles.File, capturedAtMS int64) (InventoryObservation, ExtractionStatus) {
	provider := NormalizeProvider(file.Provider)
	physicalName := strings.TrimSpace(file.Name)
	authIndex := strings.ToLower(strings.TrimSpace(file.AuthIndex))
	sourceAuthID := strings.TrimSpace(file.ID)
	attrs, _ := file.Raw["attributes"].(map[string]any)
	source, hasSource := file.Raw["source"]
	apiKey := strings.EqualFold(readMapString(file.Raw, "account_type"), "api_key")
	pluginVirtual := file.RuntimeOnly || isPluginVirtualRaw(file.Raw) || (source == "memory" && !apiKey)
	if apiKey && !pluginVirtual {
		return InventoryObservation{}, SkippedConfigAPIKey
	}
	locator := InventoryObservation{Provider: provider, PhysicalName: physicalName, AuthIndex: authIndex, SourceAuthID: sourceAuthID}
	if provider == "" || physicalName == "" || authIndex == "" || capturedAtMS < 0 || file.AccountIDInvalid || file.AccountSnapshotInvalid ||
		hasConflictingRawEmail(file.Raw, physicalName, file.AccountSnapshot) {
		return locator, BlockedInvalid
	}
	fileSizeBytes := positiveInt64(file.Raw["size"])
	fileModTimeMS := authFileModTimeMS(file.Raw)
	fileBackedProven := false
	if !pluginVirtual {
		rawPath, hasPath := file.Raw["path"]
		attrPath, hasAttrPath := attrs["path"]
		if hasSource || hasPath || hasAttrPath {
			matchingPath := func(raw any) bool {
				path, ok := raw.(string)
				return ok && filepath.Base(strings.TrimSpace(path)) == physicalName
			}
			if source != "file" || !(hasPath || hasAttrPath) ||
				(hasPath && !matchingPath(rawPath)) || (hasAttrPath && !matchingPath(attrPath)) {
				// Block both locators when a logical alias claims a physical sibling.
				for _, p := range []any{rawPath, attrPath} {
					if path, ok := p.(string); ok && strings.TrimSpace(path) != "" {
						locator.PhysicalName = filepath.Base(strings.TrimSpace(path))
						break
					}
				}
				return locator, BlockedInvalid
			}
			fileBackedProven = fileSizeBytes > 0 && fileModTimeMS > 0
		}
	}

	projectID := usageidentity.ProjectIDSnapshot(provider, readNonSecretProjectID(file.Raw))
	accountID := ""
	if provider == "codex" {
		accountID = strings.TrimSpace(file.AccountID)
		if !ValidateAccountID(accountID) {
			accountID = ""
		}
	} else {
		if file.Raw != nil {
			accountID = readNonSecretAccountID(file.Raw)
		} else if candidate := strings.TrimSpace(file.AccountID); candidate != "" && candidate != projectID && ValidateAccountID(candidate) {
			accountID = candidate
		}
	}

	accountSnapshot := strings.TrimSpace(file.AccountSnapshot)
	if accountSnapshot == "" && provider != "codex" && file.Raw != nil {
		accountSnapshot = firstNonEmptyMapString(file.Raw, "account", "email", "display_account", "displayAccount")
	}
	if email, ok := ExtractPlainEmail(readMapString(file.Raw, "email"), physicalName); ok {
		accountSnapshot = email
	}
	if !ValidateAccountSnapshot(accountSnapshot) {
		accountSnapshot = ""
	}

	kind := CredentialKindOAuthFile
	memberDiscriminator := ""
	runtimeOnly := pluginVirtual
	backingSourceName := ""
	if virtualSource, ok := attrs["virtual_source"].(string); ok && virtualSource != "" {
		backingSourceName = filepath.Base(virtualSource)
	}
	if runtimeOnly {
		kind = CredentialKindPluginVirtual
		memberDiscriminator = derivePluginVirtualMemberDiscriminator(
			physicalName,
			sourceAuthID,
			authIndex,
			accountSnapshot,
			accountID,
			projectID,
		)
	}

	obs := InventoryObservation{
		SourceAuthID:        sourceAuthID,
		AuthIndex:           authIndex,
		Provider:            provider,
		PhysicalName:        physicalName,
		BackingSourceName:   backingSourceName,
		AccountSnapshot:     accountSnapshot,
		AccountIDSnapshot:   accountID,
		ProjectIDSnapshot:   projectID,
		MemberDiscriminator: memberDiscriminator,
		CredentialKind:      kind,
		RuntimeOnly:         runtimeOnly,
		FileBackedProven:    fileBackedProven,
		FileSizeBytes:       fileSizeBytes,
		FileModTimeMS:       fileModTimeMS,
		CapturedAtMS:        capturedAtMS,
	}.Normalize()
	if obs.Validate() != nil {
		return locator, BlockedInvalid
	}
	return obs, Extracted
}

func isPluginVirtualRaw(raw map[string]any) bool {
	attrs, _ := raw["attributes"].(map[string]any)
	return raw["plugin_virtual"] == true || attrs["plugin_virtual"] == true ||
		strings.EqualFold(readMapString(attrs, "plugin_virtual"), "true") || readMapString(attrs, "virtual_source") != ""
}

func authFileModTimeMS(raw map[string]any) int64 {
	if t, err := time.Parse(time.RFC3339Nano, readMapString(raw, "modtime")); err == nil && t.UnixMilli() > 0 {
		return t.UnixMilli()
	}
	return positiveInt64(raw["modtime"])
}

func positiveInt64(raw any) int64 {
	var n int64
	switch v := raw.(type) {
	case int64:
		n = v
	case int:
		n = int64(v)
	case json.Number:
		return positiveInt64(v.String())
	case string:
		var err error
		n, err = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0
		}
	case float64:
		if v > 0 && v < 1<<63 && float64(int64(v)) == v {
			n = int64(v)
		}
	}
	return max(n, 0)
}

func derivePluginVirtualMemberDiscriminator(
	physicalName string,
	sourceAuthID string,
	authIndex string,
	accountSnapshot string,
	accountID string,
	projectID string,
) string {
	var parts []string
	if sourceAuthID != "" &&
		!strings.EqualFold(sourceAuthID, physicalName) &&
		!strings.EqualFold(sourceAuthID, authIndex) &&
		ValidateIdentifierField(sourceAuthID) &&
		!strings.ContainsAny(sourceAuthID, "/\\") {
		parts = append(parts, "id:"+sourceAuthID)
	}
	if accountID != "" && ValidateAccountID(accountID) {
		parts = append(parts, "acct:"+accountID)
	}
	member := accountSnapshot
	if member != "" &&
		!strings.EqualFold(member, physicalName) &&
		!strings.EqualFold(member, sourceAuthID) &&
		ValidateIdentifierField(member) {
		if email, ok := ExtractPlainEmail(member, physicalName); ok {
			member = email
		}
		parts = append(parts, "member:"+member)
	}
	if projectID != "" && ValidateProjectID(projectID) {
		parts = append(parts, "proj:"+projectID)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "|")
}

var plainEmailLocalPattern = regexp.MustCompile("^[a-z0-9](?:[a-z0-9._%+-]{0,62}[a-z0-9])?$")

// ExtractPlainEmail rejects filenames, malformed mailbox syntax, and oversized
// display labels before normalizing the address used as credential identity evidence.
func ExtractPlainEmail(value, authFileName string) (string, bool) {
	if value == "" || len(value) > 254 || strings.TrimSpace(value) != value || !validPrintableText(value) {
		return "", false
	}
	for i := range len(value) {
		if value[i] < 0x21 || value[i] > 0x7e {
			return "", false
		}
	}
	lower := strings.ToLower(value)
	if strings.EqualFold(value, strings.TrimSpace(authFileName)) || strings.HasSuffix(lower, ".json") ||
		strings.Count(lower, "@") != 1 {
		return "", false
	}
	local, domain, _ := strings.Cut(lower, "@")
	if len(local) == 0 || len(local) > 64 || strings.Contains(local, "..") || !plainEmailLocalPattern.MatchString(local) {
		return "", false
	}
	if len(domain) < 3 || len(domain) > 253 || !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := range len(label) {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", false
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return "", false
	}
	for i := range len(tld) {
		if tld[i] < 'a' || tld[i] > 'z' {
			return "", false
		}
	}
	if hasSecretTokenPrefix(local) {
		return "", false
	}
	return lower, true
}

func hasConflictingRawEmail(raw map[string]any, physicalName, accountSnapshot string) bool {
	prior, _ := ExtractPlainEmail(accountSnapshot, physicalName)
	for _, key := range []string{"email", "account", "display_account", "displayAccount"} {
		if email, ok := ExtractPlainEmail(readMapString(raw, key), physicalName); ok {
			if prior != "" && prior != email {
				return true
			}
			prior = email
		}
	}
	return false
}

func readNonSecretProjectID(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	keys := []string{"project_id", "projectId", "gemini_virtual_project", "geminiVirtualProject"}
	if val := firstNonEmptyMapString(raw, keys...); val != "" && ValidateProjectID(val) {
		return val
	}
	for _, container := range []string{"metadata", "attributes"} {
		if child, ok := raw[container].(map[string]any); ok && child != nil {
			if val := firstNonEmptyMapString(child, keys...); val != "" && ValidateProjectID(val) {
				return val
			}
		}
	}
	return ""
}

func readNonSecretAccountID(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	keys := []string{"account_id", "accountId", "chatgpt_account_id", "chatgptAccountId", "sub"}
	if val := firstNonEmptyMapString(raw, keys...); val != "" && ValidateAccountID(val) {
		return val
	}
	for _, container := range []string{"metadata", "attributes"} {
		if child, ok := raw[container].(map[string]any); ok && child != nil {
			if val := firstNonEmptyMapString(child, keys...); val != "" && ValidateAccountID(val) {
				return val
			}
		}
	}
	return ""
}

func firstNonEmptyMapString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if val := readMapString(m, key); val != "" {
			return val
		}
	}
	return ""
}

func readMapString(m map[string]any, key string) string {
	raw, ok := m[key]
	if !ok || raw == nil {
		return ""
	}
	switch typed := raw.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return strings.TrimSpace(typed.String())
	default:
		return ""
	}
}

var snapshotIDPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,127}$")
var accountSnapshotPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$")
var operatorReasonPattern = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,63}$")
var evidenceSummaryPattern = regexp.MustCompile("^[a-z0-9_]+=[A-Za-z0-9._:@/-]{1,64}(;[a-z0-9_]+=[A-Za-z0-9._:@/-]{1,64})*$")

func hasSecretTokenPrefix(token string) bool {
	lower := strings.ToLower(token)
	for _, prefix := range [...]string{
		"sk-", "sk_live_", "pk_live_", "rk_live_", "whsec_", "aiza", "eyj", "ya29.", "1//", "bearer",
		"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "xoxb-", "xoxp-", "xoxa-", "akia", "asia",
		"cpa_", "cpa-", "cpamp_", "cpamp-", "cmp_admin_", "npm_", "pypi-", "glpat-", "hf_",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func containsSecretLikeToken(value string) bool {
	delimiter := func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(" ,;=:?&\"'()[]{}|#", r)
	}
	isOpaque := func(token string) bool {
		if len(token) < 24 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 ||
			isUUID(token) || strings.HasSuffix(strings.ToLower(token), ".json") {
			return false
		}
		_, email := ExtractPlainEmail(token, "")
		return !email
	}
	if hasSecretTokenPrefix(strings.TrimSpace(value)) {
		return true
	}
	for _, token := range strings.FieldsFunc(value, delimiter) {
		if hasSecretTokenPrefix(token) || isOpaque(token) {
			return true
		}
		// Check path components without losing a 1// prefix.
		for i, start := 0, 0; i <= len(token); i++ {
			if i == len(token) || token[i] == '/' || token[i] == '\\' {
				if (start > 0 && hasSecretTokenPrefix(token[start:])) || isOpaque(token[start:i]) {
					return true
				}
				start = i + 1
			}
		}
	}
	return false
}

func ValidateProjectID(v string) bool {
	return v == "" || snapshotIDPattern.MatchString(v) && !containsSecretLikeToken(v)
}

func ValidateAccountID(v string) bool {
	return v == "" || snapshotIDPattern.MatchString(v) && !containsSecretLikeToken(v)
}

func ValidateAccountSnapshot(v string) bool {
	if !validPrintableText(v) || strings.ContainsAny(v, "=?&") || strings.Contains(v, "://") || containsSecretLikeToken(v) {
		return false
	}
	_, email := ExtractPlainEmail(v, "")
	return v == "" || email || accountSnapshotPattern.MatchString(v)
}

func ValidateIdentifierField(v string) bool {
	return utf8.RuneCountInString(v) <= 256 && validPrintableText(v) &&
		!strings.ContainsAny(v, "?&=") && !strings.Contains(v, "://") && !containsSecretLikeToken(v)
}

func ValidateOperatorReason(v string) bool {
	return v == "" || operatorReasonPattern.MatchString(v) && !containsSecretLikeToken(v)
}

func ValidateEvidenceSummary(v string) bool {
	if v == "" {
		return true
	}
	if len(v) > 512 || !evidenceSummaryPattern.MatchString(v) {
		return false
	}
	for _, pair := range strings.Split(v, ";") {
		key, value, _ := strings.Cut(pair, "=")
		switch key {
		case "receipt_sha256":
			if !isHex(value, 64) {
				return false
			}
		case "source_capture_id":
			if !ValidateCaptureID(value) {
				return false
			}
		case "upgrade_attempt":
			if !validateUpgradeAttempt(value) || strings.Contains(value, "://") {
				return false
			}
		case "mode", "old_events", "new_events", "confidence", "reason_code":
			if containsSecretLikeToken(value) || strings.Contains(value, "://") {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func ValidateBoundedNonSecret(v string, maxLen int) bool {
	return len(v) <= maxLen && validPrintableText(v) && !containsSecretLikeToken(v)
}

func validPrintableText(v string) bool {
	return utf8.ValidString(v) && strings.IndexFunc(v, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsControl(r) }) < 0
}

func isUUID(v string) bool {
	if len(v) != 36 || v[8] != '-' || v[13] != '-' || v[18] != '-' || v[23] != '-' {
		return false
	}
	return isHex(strings.ReplaceAll(v, "-", ""), 32)
}

func isHex(v string, size int) bool {
	if len(v) != size {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

// ValidateCaptureID accepts IDs in the generated source inventory format.
func ValidateCaptureID(v string) bool {
	timeAndDigest, ok := strings.CutPrefix(v, "src-inv-")
	if !ok {
		return false
	}
	ts, digest, hasDash := strings.Cut(timeAndDigest, "-")
	if !hasDash || ts == "" || len(ts) > 19 || ts[0] == '0' {
		return false
	}
	ms, err := strconv.ParseUint(ts, 10, 63)
	return err == nil && ms > 0 && isHex(digest, 12)
}

func validateUpgradeAttempt(v string) bool {
	if rest, ok := strings.CutPrefix(v, "upgrade-cpa-import:"); ok {
		digest, attempt, retry := strings.Cut(rest, ":attempt:")
		if !isHex(digest, 32) {
			return false
		}
		if !retry {
			return true
		}
		n, err := strconv.ParseUint(attempt, 10, 63)
		return err == nil && n > 1
	}
	return ValidateBoundedNonSecret(v, 128)
}

func validateBaseURLHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
		}
	}
	return true
}

// ValidateBaseURLText accepts optional lineage URLs in sanitized form only.
func ValidateBaseURLText(v string) bool {
	if v == "" {
		return true
	}
	if len(v) > 512 || !validPrintableText(v) || sanitizeBaseURL(v) != v {
		return false
	}
	u, err := url.Parse(v)
	if err != nil || !validateBaseURLHost(u.Hostname()) {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if !ValidateBoundedNonSecret(segment, 128) {
			return false
		}
	}
	return true
}

func validObservationText(o InventoryObservation) bool {
	return (o.CaptureID == "" || ValidateCaptureID(o.CaptureID)) && ValidateBaseURLText(o.SourceBaseURL) &&
		ValidateIdentifierField(o.SourceAuthID) && ValidateBoundedNonSecret(o.PhysicalName, 256) &&
		ValidateIdentifierField(o.BackingSourceName) && !strings.ContainsAny(o.BackingSourceName, "/\\") &&
		ValidateBoundedNonSecret(o.AuthIndex, 64) && ValidateBoundedNonSecret(o.Provider, 64) &&
		ValidateAccountSnapshot(o.AccountSnapshot) && ValidateAccountID(o.AccountIDSnapshot) &&
		ValidateProjectID(o.ProjectIDSnapshot) && ValidateIdentifierField(o.MemberDiscriminator)
}

func validLinkText(l LineageLink) bool {
	if !ValidateAccountSnapshot(l.AccountSnapshot) || !ValidateAccountID(l.AccountIDSnapshot) || !ValidateProjectID(l.ProjectIDSnapshot) ||
		(l.SourceCaptureID != "" && !ValidateCaptureID(l.SourceCaptureID)) || !validateUpgradeAttempt(l.UpgradeAttempt) ||
		!ValidateIdentifierField(l.MemberDiscriminator) || (l.LineageKey != "" && !isHex(l.LineageKey, 64)) ||
		(l.SourceDigest != "" && !isHex(l.SourceDigest, 64)) || !ValidateIdentifierField(l.OldSourceAuthID) ||
		!ValidateIdentifierField(l.NewSourceAuthID) || !ValidateOperatorReason(l.RevokeReason) {
		return false
	}
	for _, v := range []string{l.Provider, l.OldAuthIndex, l.NewAuthIndex, l.DestinationRuntimeGeneration} {
		if !ValidateBoundedNonSecret(v, 128) {
			return false
		}
	}
	for _, v := range []string{l.OldFileName, l.NewFileName} {
		if !ValidateBoundedNonSecret(v, 256) {
			return false
		}
	}
	return ValidateEvidenceSummary(l.EvidenceSummary)
}

func sanitizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Opaque != "" || parsed.Hostname() == "" ||
		(!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

func sortObservations(items []InventoryObservation) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.PhysicalName != b.PhysicalName {
			return a.PhysicalName < b.PhysicalName
		}
		if a.CredentialKind != b.CredentialKind {
			return a.CredentialKind < b.CredentialKind
		}
		if a.AuthIndex != b.AuthIndex {
			return a.AuthIndex < b.AuthIndex
		}
		if a.SourceAuthID != b.SourceAuthID {
			return a.SourceAuthID < b.SourceAuthID
		}
		return a.MemberDiscriminator < b.MemberDiscriminator
	})
}

func writeLenPrefixedField(h interface{ Write([]byte) (int, error) }, value string) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(value)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(value))
}
