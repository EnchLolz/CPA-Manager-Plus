package cpaupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	runtimeservice "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/runtime"
)

const (
	discoverySchemaVersion       = 1
	releaseMetadataSchemaVersion = 1
	discoveryCooldown            = 5 * time.Second
	discoveryFreshness           = 7 * time.Hour
	discoverySaveTimeout         = 5 * time.Second
	maxPersistedErrorBytes       = 512
	maxAppliedActivationReceipts = 64
	legacyUnsupportedCPAMajorMsg = "CPA hot updates require a v8 release"
)

type Store interface {
	LoadCPAUpdateCheck(context.Context) ([]byte, error)
	SaveCPAUpdateCheck(context.Context, []byte) error
}

// ReleaseMetadataStore persists optional release display metadata separately
// from cpa_update_check_v1 so same-schema binary rollbacks remain compatible
// with older strict v1 readers.
type ReleaseMetadataStore interface {
	LoadCPAUpdateReleaseMetadata(context.Context) ([]byte, error)
	SaveCPAUpdateReleaseMetadata(context.Context, []byte) error
}

type DiscoveryState struct {
	SchemaVersion int       `json:"schema_version"`
	LastAttemptAt time.Time `json:"last_attempt_at"`
	LastSuccessAt time.Time `json:"last_success_at"`
	LastError     string    `json:"last_error,omitempty"`
	TargetVersion string    `json:"target_version,omitempty"`
}

type persistedReleaseMetadata struct {
	SchemaVersion int        `json:"schema_version"`
	TargetVersion string     `json:"target_version"`
	LastSuccessAt time.Time  `json:"last_success_at"`
	ReleaseNotes  string     `json:"release_notes,omitempty"`
	ReleaseURL    string     `json:"release_url,omitempty"`
	PublishedAt   *time.Time `json:"published_at,omitempty"`
}

type releaseMetadataSyncMode uint8

const (
	releaseMetadataKeep releaseMetadataSyncMode = iota
	releaseMetadataSave
	releaseMetadataClear
)
type StatusState string

const (
	StateNeverChecked      StatusState = "never_checked"
	StateUpToDate          StatusState = "up_to_date"
	StateUpdateAvailable   StatusState = "update_available"
	StateAheadOfStable     StatusState = "ahead_of_stable"
	StateUnknownVersion    StatusState = "unknown_version"
	StateUnsupported       StatusState = "unsupported"
	StateManagedExternally StatusState = "managed_externally"
)

type Status struct {
	Mode              model.RuntimeMode `json:"mode"`
	State             StatusState       `json:"state"`
	CurrentVersion    string            `json:"current_version,omitempty"`
	ActiveArtifactID  string            `json:"active_artifact_id,omitempty"`
	TargetVersion     string            `json:"target_version,omitempty"`
	ReleaseNotes      string            `json:"release_notes,omitempty"`
	ReleaseURL        string            `json:"release_url,omitempty"`
	PublishedAt       *time.Time        `json:"published_at,omitempty"`
	LastSuccessAt     time.Time         `json:"last_success_at"`
	LastError         string            `json:"last_error,omitempty"`
	Stale             bool              `json:"stale"`
	PrepareSupported  bool              `json:"prepare_supported"`
	ActivateSupported bool              `json:"activate_supported"`
	Actionable        bool              `json:"actionable"`
	Baseline          *BaselineStatus   `json:"baseline,omitempty"`
}

type appliedActivationReceipt struct {
	operationID         string
	runtimeIdentity     model.RuntimeIdentity
	runtimeGeneration   model.RuntimeGeneration
	operationGeneration model.RuntimeGeneration
	previousArtifactID  model.RuntimeArtifactID
	targetVersion       string
	appliedArtifactID   model.RuntimeArtifactID
}

// Service coordinates CPA update discovery and embedded update mutations.
// Lock order: mutationMu -> mu (never acquire mutationMu while holding mu).
type Service struct {
	mutationMu             sync.Mutex
	mu                     sync.Mutex
	store                  Store
	runtime                runtimeservice.RuntimeClient
	artifact               BaselineArtifactClient
	mode                   model.RuntimeMode
	modeResolver           func() model.RuntimeMode
	isProductComplete      func(context.Context) (bool, error)
	source                 stableReleaseSource
	now                    func() time.Time
	loaded                 bool
	persistenceFailed      bool
	state                  DiscoveryState
	releaseMeta            *persistedReleaseMetadata
	releaseMetaPending     releaseMetadataSyncMode
	appliedActivations     map[string]appliedActivationReceipt
	appliedActivationOrder []string
}

func New(store Store, runtimeClient runtimeservice.RuntimeClient, mode model.RuntimeMode) *Service {
	return &Service{
		store:              store,
		runtime:            runtimeClient,
		mode:               mode,
		source:             newOfficialReleaseSource(),
		now:                time.Now,
		appliedActivations: make(map[string]appliedActivationReceipt),
	}
}

func (s *Service) WithModeResolver(resolve func() model.RuntimeMode) *Service {
	s.modeResolver = resolve
	return s
}

// WithProductCompleteProbe configures a read-only installation authority. No
// probe means the service cannot authorize CPA updates.
func (s *Service) WithProductCompleteProbe(probe func(context.Context) (bool, error)) *Service {
	s.isProductComplete = probe
	return s
}

// WithArtifactClient adds Supervisor baseline support to Embedded installations.
func (s *Service) WithArtifactClient(client BaselineArtifactClient) *Service {
	if client == nil {
		s.artifact = nil
		return s
	}
	if typed, ok := client.(*runtimeservice.ArtifactClient); ok && typed == nil {
		s.artifact = nil
		return s
	}
	s.artifact = client
	return s
}

// WithClock overrides the clock used for discovery cooldown and freshness
// evaluation. Passing nil restores time.Now.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now == nil {
		s.now = time.Now
		return s
	}
	s.now = now
	return s
}

func (s *Service) currentMode() model.RuntimeMode {
	if s.modeResolver != nil {
		return s.modeResolver()
	}
	return s.mode
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.currentMode().IsValid() {
		return Status{}, errors.New("CPA update Runtime mode is invalid")
	}
	if err := s.load(ctx); err != nil {
		return Status{}, err
	}
	return s.project(ctx)
}

func (s *Service) Check(ctx context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.currentMode().IsValid() {
		return Status{}, errors.New("CPA update Runtime mode is invalid")
	}
	if err := s.load(ctx); err != nil {
		return Status{}, err
	}
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if err := s.checkDiscovery(ctx); err != nil {
		log.Printf("CPA update discovery persistence failed: %v", err)
		return Status{}, err
	}
	// The outcome is now durable, but there is no reason to observe the
	// Runtime for an HTTP request that has already gone away.
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	return s.project(ctx)
}

func (s *Service) load(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	if s.store == nil {
		return errors.New("CPA update discovery store is unavailable")
	}
	data, err := s.store.LoadCPAUpdateCheck(ctx)
	if err != nil {
		return fmt.Errorf("load CPA update discovery state: %w", err)
	}
	state := DiscoveryState{SchemaVersion: discoverySchemaVersion}
	if len(data) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&state); err != nil {
			return errors.New("invalid persisted CPA update discovery state")
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return errors.New("invalid trailing persisted CPA update discovery state")
		}
		if err := validateDiscoveryState(state); err != nil {
			return fmt.Errorf("unsupported persisted CPA update discovery state: %w", err)
		}
	}
	// Earlier binaries could cache any stable major. Read those records for
	// compatibility, but never expose the old target as a recommendation.
	if _, err := parseSupportedUpdateVersion(state.TargetVersion); errors.Is(err, errUnsupportedCPAMajor) {
		blockUnsupportedTarget(&state)
	}
	var releaseMeta *persistedReleaseMetadata
	if state.TargetVersion != "" && !state.LastSuccessAt.IsZero() {
		if metaStore, ok := s.store.(ReleaseMetadataStore); ok {
			metaData, metaErr := metaStore.LoadCPAUpdateReleaseMetadata(ctx)
			if metaErr != nil {
				log.Printf("cpaupdate: load release metadata: %v", metaErr)
			} else if len(metaData) > 0 {
				decoded, decodeErr := decodePersistedReleaseMetadata(metaData, state.TargetVersion, state.LastSuccessAt)
				if decodeErr != nil {
					log.Printf("cpaupdate: ignore invalid persisted release metadata: %v", decodeErr)
				} else {
					releaseMeta = decoded
				}
			}
		}
	}
	s.state = state
	s.releaseMeta = releaseMeta
	s.releaseMetaPending = releaseMetadataKeep
	s.loaded = true
	return nil
}

func decodePersistedReleaseMetadata(data []byte, targetVersion string, lastSuccessAt time.Time) (*persistedReleaseMetadata, error) {
	var meta persistedReleaseMetadata
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&meta); err != nil {
		return nil, errors.New("invalid persisted CPA release metadata")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid trailing persisted CPA release metadata")
	}
	if err := validatePersistedReleaseMetadata(meta, targetVersion, lastSuccessAt); err != nil {
		return nil, err
	}
	if meta.PublishedAt != nil {
		utc := meta.PublishedAt.UTC()
		meta.PublishedAt = &utc
	}
	return &meta, nil
}

func validatePersistedReleaseMetadata(meta persistedReleaseMetadata, targetVersion string, lastSuccessAt time.Time) error {
	if meta.SchemaVersion != releaseMetadataSchemaVersion {
		return fmt.Errorf("schema version %d", meta.SchemaVersion)
	}
	if targetVersion == "" || lastSuccessAt.IsZero() {
		return errors.New("release metadata requires active discovery target")
	}
	if meta.TargetVersion != targetVersion {
		return errors.New("release metadata target_version mismatch")
	}
	if _, err := parseStableVersion(meta.TargetVersion); err != nil {
		return errors.New("release metadata target_version is not canonical stable semver")
	}
	if meta.LastSuccessAt.IsZero() || !meta.LastSuccessAt.Equal(lastSuccessAt) {
		return errors.New("release metadata last_success_at mismatch")
	}
	if err := validateReleaseNotes(meta.ReleaseNotes); err != nil {
		return err
	}
	if meta.ReleaseURL != "" && !isSafeOfficialCPAReleaseURL(meta.ReleaseURL, meta.TargetVersion) {
		return errors.New("release_url is not a canonical official CPA release URL")
	}
	if meta.PublishedAt != nil && meta.PublishedAt.IsZero() {
		return errors.New("published_at must not be zero")
	}
	return nil
}

func validateDiscoveryState(state DiscoveryState) error {
	if state.SchemaVersion != discoverySchemaVersion {
		return fmt.Errorf("schema version %d", state.SchemaVersion)
	}
	if state.LastAttemptAt.IsZero() {
		if !state.LastSuccessAt.IsZero() || state.LastError != "" || state.TargetVersion != "" {
			return errors.New("discovery evidence requires last_attempt_at")
		}
	}
	if state.LastSuccessAt.IsZero() != (state.TargetVersion == "") {
		return errors.New("target_version and last_success_at must be present together")
	}
	if state.TargetVersion != "" {
		if _, err := parseStableVersion(state.TargetVersion); err != nil {
			return errors.New("target_version is not canonical stable semver")
		}
	}
	if state.LastError != "" {
		if state.LastError != strings.TrimSpace(state.LastError) ||
			!utf8.ValidString(state.LastError) || len([]byte(state.LastError)) > maxPersistedErrorBytes {
			return errors.New("last_error has invalid shape")
		}
	}
	if !state.LastSuccessAt.IsZero() {
		if state.LastError == "" && state.LastSuccessAt.Before(state.LastAttemptAt) {
			return errors.New("successful discovery timestamp precedes last attempt")
		}
		if state.LastError != "" && state.LastAttemptAt.Before(state.LastSuccessAt) {
			return errors.New("failed discovery timestamp precedes last success")
		}
	}
	return nil
}

func (s *Service) checkDiscovery(ctx context.Context) error {
	now := s.now().UTC()
	if !s.state.LastAttemptAt.IsZero() {
		elapsed := now.Sub(s.state.LastAttemptAt)
		if elapsed >= 0 && elapsed < discoveryCooldown {
			if !s.persistenceFailed {
				return nil
			}
			return s.save(ctx)
		}
	}
	s.state.LastAttemptAt = now
	if s.source == nil {
		s.state.LastError = "official CPA release source is unavailable"
		return s.save(ctx)
	}
	release, err := s.source.LatestStable(ctx)
	if err == nil {
		if _, parseErr := parseSupportedUpdateVersion(release.Version); parseErr != nil {
			err = parseErr
		}
	}
	if errors.Is(err, errUnsupportedCPAMajor) {
		blockUnsupportedTarget(&s.state)
		s.releaseMeta = nil
		s.releaseMetaPending = releaseMetadataClear
	} else if err != nil {
		s.state.LastError = boundedError(err)
		if s.releaseMeta != nil &&
			(s.state.TargetVersion == "" || s.state.LastSuccessAt.IsZero() ||
				s.releaseMeta.TargetVersion != s.state.TargetVersion ||
				!s.releaseMeta.LastSuccessAt.Equal(s.state.LastSuccessAt)) {
			s.releaseMeta = nil
		}
	} else {
		releaseURL := release.ReleaseURL
		if releaseURL != "" && !isSafeOfficialCPAReleaseURL(releaseURL, release.Version) {
			releaseURL = canonicalOfficialCPAReleaseURL(release.Version)
		}
		var publishedAt *time.Time
		if release.PublishedAt != nil && !release.PublishedAt.IsZero() {
			utc := release.PublishedAt.UTC()
			publishedAt = &utc
		}
		s.state.TargetVersion = release.Version
		s.state.LastSuccessAt = now
		s.state.LastError = ""
		s.releaseMeta = &persistedReleaseMetadata{
			SchemaVersion: releaseMetadataSchemaVersion,
			TargetVersion: release.Version,
			LastSuccessAt: now,
			ReleaseNotes:  sanitizeReleaseNotes(release.ReleaseNotes),
			ReleaseURL:    releaseURL,
			PublishedAt:   publishedAt,
		}
		s.releaseMetaPending = releaseMetadataSave
	}
	return s.save(ctx)
}

func blockUnsupportedTarget(state *DiscoveryState) {
	state.TargetVersion = ""
	state.LastSuccessAt = time.Time{}
	state.LastError = errUnsupportedCPAMajor.Error()
}

func (s *Service) save(ctx context.Context) error {
	// Until the candidate is committed, neither status nor mutations may
	// treat it as a durable recommendation, including on validation failure.
	s.persistenceFailed = true
	if err := validateDiscoveryState(s.state); err != nil {
		return fmt.Errorf("validate CPA update discovery state: %w", err)
	}
	data, err := json.Marshal(s.state)
	if err != nil {
		return fmt.Errorf("encode CPA update discovery state: %w", err)
	}
	// Discovery is cancellable, but recording its outcome is a bounded
	// consistency operation. A disconnected browser must not poison it.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discoverySaveTimeout)
	defer cancel()
	if err := s.store.SaveCPAUpdateCheck(saveCtx, data); err != nil {
		return fmt.Errorf("save CPA update discovery state: %w", err)
	}
	s.persistenceFailed = false
	s.saveReleaseMetadata(saveCtx)
	return nil
}

func (s *Service) saveReleaseMetadata(ctx context.Context) {
	metaStore, ok := s.store.(ReleaseMetadataStore)
	if !ok {
		s.releaseMetaPending = releaseMetadataKeep
		return
	}
	switch s.releaseMetaPending {
	case releaseMetadataKeep:
		return
	case releaseMetadataClear:
		if err := metaStore.SaveCPAUpdateReleaseMetadata(ctx, nil); err != nil {
			log.Printf("cpaupdate: clear release metadata: %v", err)
			return
		}
		s.releaseMetaPending = releaseMetadataKeep
		return
	case releaseMetadataSave:
		if s.releaseMeta == nil || s.state.TargetVersion == "" || s.state.LastSuccessAt.IsZero() {
			s.releaseMetaPending = releaseMetadataKeep
			return
		}
		if err := validatePersistedReleaseMetadata(*s.releaseMeta, s.state.TargetVersion, s.state.LastSuccessAt); err != nil {
			log.Printf("cpaupdate: skip invalid release metadata persistence: %v", err)
			s.releaseMeta = nil
			s.releaseMetaPending = releaseMetadataKeep
			return
		}
		metaData, err := json.Marshal(s.releaseMeta)
		if err != nil {
			log.Printf("cpaupdate: encode release metadata: %v", err)
			s.releaseMeta = nil
			s.releaseMetaPending = releaseMetadataKeep
			return
		}
		if err := metaStore.SaveCPAUpdateReleaseMetadata(ctx, metaData); err != nil {
			log.Printf("cpaupdate: save release metadata: %v", err)
			s.releaseMeta = nil
			s.releaseMetaPending = releaseMetadataKeep
			return
		}
		s.releaseMetaPending = releaseMetadataKeep
	}
}

func boundedError(err error) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "CPA update discovery failed"
	}
	if len([]byte(message)) <= maxPersistedErrorBytes {
		return message
	}
	for len([]byte(message)) > maxPersistedErrorBytes {
		_, size := utf8.DecodeLastRuneInString(message)
		message = message[:len(message)-size]
	}
	return strings.TrimSpace(message)
}

func (s *Service) project(ctx context.Context) (Status, error) {
	mode := s.currentMode()
	if !mode.IsValid() {
		return Status{}, errors.New("CPA update Runtime mode is invalid")
	}
	if s.runtime == nil {
		return Status{}, errors.New("CPA update Runtime client is unavailable")
	}
	observed, err := s.runtime.Status(ctx)
	if err != nil {
		return Status{}, fmt.Errorf("observe CPA Runtime for update status: %w", err)
	}
	// The runtime observation is independent of discovery persistence. Hide
	// the entire undurable recommendation while leaving status and retry usable.
	// Mutation authorization continues to reject persistenceFailed in discoverySnapshot.
	discovery := s.state
	var releaseMeta *persistedReleaseMetadata
	if s.persistenceFailed {
		discovery = DiscoveryState{LastError: "CPA update discovery state could not be saved; retry the update check"}
	} else if s.releaseMeta != nil &&
		discovery.TargetVersion != "" &&
		!discovery.LastSuccessAt.IsZero() &&
		s.releaseMeta.TargetVersion == discovery.TargetVersion &&
		s.releaseMeta.LastSuccessAt.Equal(discovery.LastSuccessAt) {
		releaseMeta = s.releaseMeta
	}
	status := Status{
		Mode:          mode,
		State:         StateNeverChecked,
		TargetVersion: discovery.TargetVersion,
		LastSuccessAt: discovery.LastSuccessAt,
		LastError:     discovery.LastError,
		Stale:         discoveryIsStale(discovery, s.now()),
	}
	if releaseMeta != nil && mode != model.RuntimeModeExternal {
		status.ReleaseNotes = releaseMeta.ReleaseNotes
		status.ReleaseURL = releaseMeta.ReleaseURL
		status.PublishedAt = releaseMeta.PublishedAt
	}
	if mode == model.RuntimeModeExternal {
		if err := observed.Validate(); err != nil {
			return Status{}, fmt.Errorf("validate CPA Runtime update observation: %w", err)
		}
		status.State = StateManagedExternally
		status.CurrentVersion = string(observed.CPAObservedVersion)
		return status, nil
	}

	if s.artifact != nil {
		if current, err := s.artifact.Status(ctx); err == nil {
			baseline := projectBaseline(current)
			status.Baseline = &baseline
		}
	}
	status.PrepareSupported = observed.Capabilities.Supports(model.RuntimeCapabilityPrepareUpdate)
	status.ActivateSupported = observed.Capabilities.Supports(model.RuntimeCapabilityActivateUpdate)
	artifact := observed.ActiveGatewayArtifact
	if artifact == nil {
		status.State = StateUnsupported
		return status, nil
	}
	if err := observed.Validate(); err != nil {
		return Status{}, fmt.Errorf("validate CPA Runtime update observation: %w", err)
	}
	status.CurrentVersion = artifact.Version
	status.ActiveArtifactID = string(artifact.ArtifactID)
	if status.LastError == errUnsupportedCPAMajor.Error() || status.LastError == legacyUnsupportedCPAMajorMsg {
		status.State = StateUnsupported
		return status, nil
	}
	current, err := parseStableVersion(artifact.Version)
	if err != nil {
		status.State = StateUnknownVersion
		status.Stale = s.persistenceFailed
		return status, nil
	}
	if discovery.TargetVersion == "" {
		return status, nil
	}
	target, err := parseSupportedUpdateVersion(discovery.TargetVersion)
	if err != nil {
		return Status{}, errors.New("persisted CPA update target is invalid")
	}
	switch compareStableVersions(target, current) {
	case -1:
		status.State = StateAheadOfStable
	case 0:
		status.State = StateUpToDate
	case 1:
		status.State = StateUpdateAvailable
		if !status.Stale && status.PrepareSupported && status.ActivateSupported && s.isProductComplete != nil {
			complete, probeErr := s.isProductComplete(ctx)
			status.Actionable = probeErr == nil && complete
		}
	}
	return status, nil
}

func discoveryIsStale(state DiscoveryState, now time.Time) bool {
	if state.LastSuccessAt.IsZero() || state.LastError != "" || now.Before(state.LastSuccessAt) {
		return true
	}
	return now.Sub(state.LastSuccessAt) > discoveryFreshness
}

func (s *Service) deleteAppliedActivation(operationID string) {
	if operationID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.appliedActivations) == 0 {
		return
	}
	if _, ok := s.appliedActivations[operationID]; !ok {
		return
	}
	delete(s.appliedActivations, operationID)
	filtered := s.appliedActivationOrder[:0]
	for _, id := range s.appliedActivationOrder {
		if id != operationID {
			filtered = append(filtered, id)
		}
	}
	for i := len(filtered); i < len(s.appliedActivationOrder); i++ {
		s.appliedActivationOrder[i] = ""
	}
	s.appliedActivationOrder = filtered
}
