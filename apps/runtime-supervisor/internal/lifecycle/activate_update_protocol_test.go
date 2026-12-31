package lifecycle_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/artifact"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/journal"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/lifecycle"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/protocol"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/readiness"
	"github.com/seakee/cpa-manager-plus/apps/runtime-supervisor/internal/selection"
)

type harnessStatusObserver struct {
	state readiness.State
}

func (s harnessStatusObserver) Observe(context.Context) readiness.State { return s.state }

type harnessArtifactObserver interface {
	Observation() *artifact.Observation
}

func queryProtocolStatus(t *testing.T, handler http.Handler) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/runtime/status", nil)
	req.Header.Set("Authorization", "Bearer proto-token")
	req.Header.Set(protocol.ArtifactObservationHeader, protocol.ArtifactObservationFeature)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /v1/runtime/status = %d, body = %s", resp.Code, resp.Body.String())
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode status response: %v", err)
	}
	return payload
}

func TestActivateUpdateProtocolStatusNeverAdvertisesUncommittedCandidateAfterRollbackOrAmbiguity(t *testing.T) {
	idPrior := "sha256:" + strings.Repeat("a", 64)
	idCandidate := "sha256:" + strings.Repeat("b", 64)

	t.Run("ambiguous_selection_publication_clears_public_artifact", func(t *testing.T) {
		h := lifecycle.NewActivationProtocolTestHarness(t)
		h.SetCandidateErr(selection.ErrSelectionPublicationAmbiguous)

		result, err := h.RunActivate(t.Context())
		if err != nil || result.State != journal.StateFailed {
			t.Fatalf("ActivateUpdate() = %+v, %v", result, err)
		}

		artObs, ok := h.FakeObserver.(harnessArtifactObserver)
		if !ok {
			t.Fatalf("FakeObserver %T does not implement Observation()", h.FakeObserver)
		}
		protoHandler, err := protocol.NewHandler(protocol.Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             "proto-token",
			Status:            harnessStatusObserver{state: readiness.Ready},
			Recovery:          h.Executor,
			Artifact:          artObs,
			ActivationStatus:  h.Executor,
		})
		if err != nil {
			t.Fatal(err)
		}
		status := queryProtocolStatus(t, protoHandler)
		if status["activeGatewayArtifact"] != nil {
			t.Fatalf("ambiguous selection advertised artifact = %#v, want nil (must not advertise candidate B %s)", status["activeGatewayArtifact"], idCandidate)
		}
		if gotVer, _ := status["cpaObservedVersion"].(string); gotVer != "" {
			t.Fatalf("ambiguous selection cpaObservedVersion = %q, want empty", gotVer)
		}
	})

	t.Run("failed_rollback_with_valid_prior_restores_prior_in_protocol_status", func(t *testing.T) {
		h := lifecycle.NewActivationProtocolTestHarness(t)
		h.SetUnknownB()

		result, err := h.RunActivate(t.Context())
		if err != nil || result.State != journal.StateFailed || result.FailureCode != "activation_rollback_failed" {
			t.Fatalf("ActivateUpdate() = %+v, %v", result, err)
		}

		artObs := h.FakeObserver.(harnessArtifactObserver)
		protoHandler, err := protocol.NewHandler(protocol.Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             "proto-token",
			Status:            harnessStatusObserver{state: readiness.Offline},
			Recovery:          h.Executor,
			Artifact:          artObs,
			ActivationStatus:  h.Executor,
		})
		if err != nil {
			t.Fatal(err)
		}
		status := queryProtocolStatus(t, protoHandler)
		artMap, ok := status["activeGatewayArtifact"].(map[string]any)
		if !ok || artMap["artifactId"] != idPrior {
			t.Fatalf("failed rollback activeGatewayArtifact = %#v, want prior %q (not candidate %q)", status["activeGatewayArtifact"], idPrior, idCandidate)
		}
	})

	t.Run("failed_rollback_without_refreshable_prior_clears_protocol_artifact", func(t *testing.T) {
		h := lifecycle.NewActivationProtocolTestHarness(t)
		h.SetUnknownB()
		h.DeletePrior()

		result, err := h.RunActivate(t.Context())
		if err != nil || result.State != journal.StateFailed || result.FailureCode != "activation_rollback_failed" {
			t.Fatalf("ActivateUpdate() = %+v, %v", result, err)
		}

		artObs := h.FakeObserver.(harnessArtifactObserver)
		protoHandler, err := protocol.NewHandler(protocol.Config{
			RuntimeIdentity:   "runtime-01",
			RuntimeGeneration: 7,
			Token:             "proto-token",
			Status:            harnessStatusObserver{state: readiness.Offline},
			Recovery:          h.Executor,
			Artifact:          artObs,
			ActivationStatus:  h.Executor,
		})
		if err != nil {
			t.Fatal(err)
		}
		status := queryProtocolStatus(t, protoHandler)
		if status["activeGatewayArtifact"] != nil {
			t.Fatalf("failed rollback without refreshable prior advertised artifact = %#v, want nil", status["activeGatewayArtifact"])
		}
	})
}
