package freshconfig

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/pluginstore"
)

func TestReconcileManagedCPAMPStoreSource(t *testing.T) {
	t.Run("adds CPAMP source while preserving custom sources", func(t *testing.T) {
		wire := &fakeWire{
			document: map[string]any{
				"plugins": map[string]any{
					"enabled":       true,
					"store-sources": []any{"https://custom.example/store.json"},
				},
			},
		}
		svc, _ := managedService(t, wire)

		if err := svc.ReconcileManagedCPAMPStoreSource(context.Background(), true); err != nil {
			t.Fatalf("reconcile add err = %v", err)
		}
		if len(wire.patches) != 1 || wire.patches[0].path != "plugins" {
			t.Fatalf("expected 1 plugins patch, got %+v", wire.patches)
		}
		got := ExtractPluginStoreSources(wire.document)
		if len(got) != 2 || got[0] != "https://custom.example/store.json" || got[1] != pluginstore.CPAMPStoreSourceURL {
			t.Fatalf("unexpected store-sources after add: %v", got)
		}

		// Second reconcile is a no-op.
		if err := svc.ReconcileManagedCPAMPStoreSource(context.Background(), true); err != nil {
			t.Fatalf("reconcile noop err = %v", err)
		}
		if len(wire.patches) != 1 || len(wire.deletes) != 0 {
			t.Fatalf("expected no-op on second reconcile: patches=%+v deletes=%+v", wire.patches, wire.deletes)
		}
	})

	t.Run("removes CPAMP source and deletes key when slice becomes empty", func(t *testing.T) {
		wire := &fakeWire{
			document: map[string]any{
				"plugins": map[string]any{
					"store-sources": []any{pluginstore.CPAMPStoreSourceURL},
				},
			},
		}
		svc, _ := managedService(t, wire)

		if err := svc.ReconcileManagedCPAMPStoreSource(context.Background(), false); err != nil {
			t.Fatalf("reconcile delete err = %v", err)
		}
		if len(wire.patches) != 0 || len(wire.deletes) != 1 || wire.deletes[0] != "plugins.store-sources" {
			t.Fatalf("expected delete plugins.store-sources, got patches=%+v deletes=%+v", wire.patches, wire.deletes)
		}
	})

	t.Run("treats 404 delete as already clean", func(t *testing.T) {
		wire := &fakeWire{
			document: map[string]any{
				"plugins": map[string]any{
					"store-sources": []any{pluginstore.CPAMPStoreSourceURL},
				},
			},
			deleteErr: cpa.ConfigWriteError{Status: http.StatusNotFound, Code: "not_found"},
		}
		svc, _ := managedService(t, wire)

		if err := svc.ReconcileManagedCPAMPStoreSource(context.Background(), false); err != nil {
			t.Fatalf("expected 404 delete to succeed, got %v", err)
		}
	})

	t.Run("external and private profiles return nil without contacting CPA", func(t *testing.T) {
		extWire := &fakeWire{document: pluginDocument(true)}
		extSvc := externalServiceForPluginTest(t, extWire)
		if err := extSvc.ReconcileManagedCPAMPStoreSource(context.Background(), true); err != nil {
			t.Fatalf("external reconcile err = %v", err)
		}
		if extWire.reads != 0 || len(extWire.patches) != 0 || len(extWire.deletes) != 0 {
			t.Fatalf("external reconcile must not touch CPA: reads=%d patches=%d deletes=%d",
				extWire.reads, len(extWire.patches), len(extWire.deletes))
		}

		privSvc, _, _, _ := privateFixture(t, false)
		if err := privSvc.ReconcileManagedCPAMPStoreSource(context.Background(), true); err != nil {
			t.Fatalf("private reconcile err = %v", err)
		}
	})
}

func TestReadAndSetCPAMPStoreSourceStatus(t *testing.T) {
	t.Run("managed read reconciles and set persists preference", func(t *testing.T) {
		wire := &fakeWire{
			document: map[string]any{
				"plugins": map[string]any{"enabled": true},
			},
		}
		svc, _ := managedService(t, wire)

		status, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
		if err != nil {
			t.Fatalf("ReadCPAMPStoreSourceStatus err = %v", err)
		}
		if status.Mode != ModeManaged || !status.Managed || !status.Editable || !status.Preference || !status.Configured {
			t.Fatalf("unexpected managed status: %+v", status)
		}
		if status.SourceURL != pluginstore.CPAMPStoreSourceURL || status.SourceName != pluginstore.CPAMPStoreSourceDisplayName {
			t.Fatalf("unexpected managed source identity: %+v", status)
		}

		persisted := true
		persistCalls := 0
		status, err = svc.SetCPAMPStoreSourceEnabled(context.Background(), false, func(_ context.Context, enabled bool) error {
			persistCalls++
			persisted = enabled
			return nil
		})
		if err != nil {
			t.Fatalf("SetCPAMPStoreSourceEnabled(false) err = %v", err)
		}
		if persistCalls != 1 || persisted {
			t.Fatalf("expected persistPreference(false) once, got calls=%d val=%v", persistCalls, persisted)
		}
		if status.Preference || status.Configured {
			t.Fatalf("expected disabled status, got %+v", status)
		}
		if len(wire.deletes) != 1 || wire.deletes[0] != "plugins.store-sources" {
			t.Fatalf("expected delete of empty store-sources, got %+v", wire.deletes)
		}
	})

	t.Run("external read performs zero writes and explicit set enforces externalWriteGate", func(t *testing.T) {
		wire := &fakeWire{
			document: map[string]any{
				"plugins": map[string]any{
					"store-sources": []any{"https://custom.example/ext.json"},
				},
			},
		}
		svc := externalServiceForPluginTest(t, wire)
		svc.externalProbe = supportedExternalVersion

		status, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
		if err != nil {
			t.Fatalf("external ReadCPAMPStoreSourceStatus err = %v", err)
		}
		if status.Mode != ModeExternal || status.Managed || !status.Editable || status.Preference || status.Configured {
			t.Fatalf("unexpected external read status: %+v", status)
		}
		if len(wire.patches) != 0 || len(wire.deletes) != 0 {
			t.Fatalf("external read mutated CPA: patches=%+v deletes=%+v", wire.patches, wire.deletes)
		}

		// Blocked v8 version gate refuses write before touching CPA.
		svc.externalProbe = func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
			return cpa.ExternalVersionReport{WriteBlocked: true}, nil
		}
		persistCalls := 0
		if _, err := svc.SetCPAMPStoreSourceEnabled(context.Background(), true, func(context.Context, bool) error {
			persistCalls++
			return nil
		}); !errors.Is(err, cpa.ErrExternalVersionUnsupported) {
			t.Fatalf("expected ErrExternalVersionUnsupported, got %v", err)
		}
		if len(wire.patches) != 0 || persistCalls != 0 {
			t.Fatalf("blocked external write reached CPA or persisted preference")
		}

		// Proven v8 version gate allows explicit enable while preserving custom sources and NOT calling persistPreference.
		svc.externalProbe = func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
			return cpa.ExternalVersionReport{WriteBlocked: false}, nil
		}
		status, err = svc.SetCPAMPStoreSourceEnabled(context.Background(), true, func(context.Context, bool) error {
			persistCalls++
			return nil
		})
		if err != nil {
			t.Fatalf("external SetCPAMPStoreSourceEnabled(true) err = %v", err)
		}
		if persistCalls != 0 {
			t.Fatalf("external write must not mutate managed preference, got %d calls", persistCalls)
		}
		if status.Mode != ModeExternal || status.Managed || !status.Editable || !status.Preference || !status.Configured {
			t.Fatalf("unexpected external enabled status: %+v", status)
		}
		got := ExtractPluginStoreSources(wire.document)
		if len(got) != 2 || got[0] != "https://custom.example/ext.json" || got[1] != pluginstore.CPAMPStoreSourceURL {
			t.Fatalf("unexpected external store-sources after enable: %v", got)
		}

		// Explicit disable removes CPAMP source and keeps custom source.
		status, err = svc.SetCPAMPStoreSourceEnabled(context.Background(), false, nil)
		if err != nil {
			t.Fatalf("external SetCPAMPStoreSourceEnabled(false) err = %v", err)
		}
		if status.Configured || status.Preference {
			t.Fatalf("expected external disabled status, got %+v", status)
		}
		got = ExtractPluginStoreSources(wire.document)
		if len(got) != 1 || got[0] != "https://custom.example/ext.json" {
			t.Fatalf("unexpected external store-sources after disable: %v", got)
		}
	})

	t.Run("private profile reports unsupported and refuses writes", func(t *testing.T) {
		privSvc, _, _, _ := privateFixture(t, false)
		status, err := privSvc.ReadCPAMPStoreSourceStatus(context.Background(), true)
		if err != nil {
			t.Fatalf("private read err = %v", err)
		}
		if status.Mode != ModePrivate || status.Managed || status.Editable || status.Configured || status.Reason != ReasonPluginStoreSourcePrivateUnsupported {
			t.Fatalf("unexpected private status: %+v", status)
		}
		if _, err := privSvc.SetCPAMPStoreSourceEnabled(context.Background(), true, nil); !errors.Is(err, ErrPluginAuthority) {
			t.Fatalf("expected ErrPluginAuthority on private set, got %v", err)
		}
	})

	t.Run("external read enforces externalWriteGate and preserves version unsupported reason", func(t *testing.T) {
		t.Run("write-blocked external CPA with readable config reports non-editable version unsupported", func(t *testing.T) {
			wire := &fakeWire{
				document: map[string]any{
					"plugins": map[string]any{
						"store-sources": []any{pluginstore.CPAMPStoreSourceURL},
					},
				},
			}
			svc := externalServiceForPluginTest(t, wire)
			svc.externalProbe = func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
				return cpa.ClassifyExternalVersion("v7.2.130"), nil
			}
			status, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
			if err != nil {
				t.Fatalf("ReadCPAMPStoreSourceStatus err = %v", err)
			}
			if status.Mode != ModeExternal || status.Managed || status.Editable || status.Reason != ReasonVersionUnsupported || !status.Configured || !status.Preference {
				t.Fatalf("unexpected write-blocked external status: %+v", status)
			}
		})

		t.Run("write-blocked pre-v8 CPA preserves version unsupported when ReadConfigDocument fails", func(t *testing.T) {
			wire := &fakeWire{
				documentErr: cpa.ErrProofUnavailable,
			}
			svc := externalServiceForPluginTest(t, wire)
			svc.externalProbe = func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
				return cpa.ClassifyExternalVersion("v7.2.130"), nil
			}
			status, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
			if err != nil {
				t.Fatalf("ReadCPAMPStoreSourceStatus err = %v", err)
			}
			if status.Mode != ModeExternal || status.Managed || status.Editable || status.Reason != ReasonVersionUnsupported {
				t.Fatalf("expected editable=false reason=%q, got %+v", ReasonVersionUnsupported, status)
			}
		})

		for _, tc := range []struct {
			name    string
			gateErr error
		}{
			{"management rejected", cpa.ErrManagementRejected},
			{"target moved", cpa.ErrExternalTargetMoved},
			{"rejection unavailable", cpa.ErrExternalRejectionUnavailable},
		} {
			t.Run("propagates "+tc.name, func(t *testing.T) {
				wire := &fakeWire{document: pluginDocument(true)}
				svc := externalServiceForPluginTest(t, wire)
				svc.externalProbe = func(context.Context, string, string) (cpa.ExternalVersionReport, error) {
					return cpa.ExternalVersionReport{}, tc.gateErr
				}
				if _, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true); !errors.Is(err, tc.gateErr) {
					t.Fatalf("ReadCPAMPStoreSourceStatus err = %v, want %v", err, tc.gateErr)
				}
				if wire.reads != 0 {
					t.Fatalf("expected ReadConfigDocument not to run when externalWriteGate failed with %v, got %d reads", tc.gateErr, wire.reads)
				}
			})
		}
	})
}

func TestManagedStoreSourceReconciliationSkipsWriteUnderWriteHold(t *testing.T) {
	t.Cleanup(func() {
		middleware.SetProcessTrialHoldGate(nil)
		middleware.ReleaseProcessTrialHold()
	})

	wire := &fakeWire{
		document: map[string]any{
			"plugins": map[string]any{
				"enabled":       true,
				"store-sources": []any{"https://custom.example/store.json"},
			},
		},
	}
	svc, _ := managedService(t, wire)

	middleware.EngageProcessTrialHold()

	if err := svc.ReconcileManagedCPAMPStoreSource(context.Background(), true); err != nil {
		t.Fatalf("ReconcileManagedCPAMPStoreSource under write hold err = %v", err)
	}
	if len(wire.patches) != 0 || len(wire.deletes) != 0 {
		t.Fatalf("ReconcileManagedCPAMPStoreSource wrote under write hold: patches=%+v deletes=%+v", wire.patches, wire.deletes)
	}

	status, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
	if err != nil {
		t.Fatalf("ReadCPAMPStoreSourceStatus under write hold err = %v", err)
	}
	if status.Mode != ModeManaged || !status.Managed || !status.Editable || !status.Preference || status.Configured {
		t.Fatalf("unexpected status under write hold: %+v", status)
	}
	if len(wire.patches) != 0 || len(wire.deletes) != 0 {
		t.Fatalf("ReadCPAMPStoreSourceStatus wrote under write hold: patches=%+v deletes=%+v", wire.patches, wire.deletes)
	}

	middleware.ReleaseProcessTrialHold()

	statusAfter, err := svc.ReadCPAMPStoreSourceStatus(context.Background(), true)
	if err != nil {
		t.Fatalf("ReadCPAMPStoreSourceStatus after release err = %v", err)
	}
	if !statusAfter.Configured || len(wire.patches) != 1 {
		t.Fatalf("expected reconciliation after write hold release: status=%+v patches=%+v", statusAfter, wire.patches)
	}
}
