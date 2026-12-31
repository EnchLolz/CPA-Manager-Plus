package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/buildinfo"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/collector"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/http/middleware"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/security"
	updatechecksvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/updatecheck"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func TestNewDoesNotGenerateDataKeyOverExistingEncryptedCPAConnection(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	protector, err := security.NewProtector([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create protector: %v", err)
	}
	legacy, err := store.Open(dbPath, protector)
	if err != nil {
		t.Fatalf("open protected fixture: %v", err)
	}
	if err := legacy.SaveManagerConfig(context.Background(), store.ManagerConfig{
		CPAConnection: store.ManagerCPAConnectionConfig{
			CPABaseURL:    "http://cpa.local:8317",
			ManagementKey: "stored-management-key",
		},
	}); err != nil {
		_ = legacy.Close()
		t.Fatalf("save protected fixture: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close protected fixture: %v", err)
	}

	dataKeyPath := filepath.Join(t.TempDir(), "missing-data.key")
	_, err = New(context.Background(), config.Config{
		DBPath:      dbPath,
		DataKeyPath: dataKeyPath,
	}, Options{})
	if err == nil || !strings.Contains(err.Error(), "data key is missing") {
		t.Fatalf("New() error = %v, want missing data key failure", err)
	}
	if _, statErr := os.Stat(dataKeyPath); !os.IsNotExist(statErr) {
		t.Fatalf("New() created replacement data key: %v", statErr)
	}
}

func TestNewRejectsInvalidPostV2CPAConnectionBeforeCreatingDataKey(t *testing.T) {
	tests := []struct {
		name          string
		setting       string
		managementKey string
	}{
		{name: "setup malformed envelope", setting: "setup", managementKey: "enc:v1:broken"},
		{name: "manager config malformed envelope", setting: "manager", managementKey: "enc:v1:broken"},
		{name: "setup plaintext", setting: "setup", managementKey: "plain-old-key"},
		{name: "manager config plaintext", setting: "manager", managementKey: "plain-old-key"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
			legacy, err := store.Open(dbPath)
			if err != nil {
				t.Fatalf("open fixture store: %v", err)
			}
			if tt.setting == "setup" {
				err = legacy.SaveSetup(context.Background(), store.Setup{
					CPAUpstreamURL: "http://cpa.local:8317",
					ManagementKey:  tt.managementKey,
				})
			} else {
				err = legacy.SaveManagerConfig(context.Background(), store.ManagerConfig{
					CPAConnection: store.ManagerCPAConnectionConfig{
						CPABaseURL:    "http://cpa.local:8317",
						ManagementKey: tt.managementKey,
					},
				})
			}
			if err != nil {
				_ = legacy.Close()
				t.Fatalf("write fixture connection: %v", err)
			}
			if err := legacy.SaveBootstrapState(context.Background(), store.BootstrapState{
				ConnectionStorageMigrationVersion: 2,
			}); err != nil {
				_ = legacy.Close()
				t.Fatalf("write migrated bootstrap state: %v", err)
			}
			if err := legacy.Close(); err != nil {
				t.Fatalf("close fixture store: %v", err)
			}

			dataKeyPath := filepath.Join(t.TempDir(), "data.key")
			_, err = New(context.Background(), config.Config{
				DBPath:      dbPath,
				DataKeyPath: dataKeyPath,
			}, Options{})
			if err == nil || !strings.Contains(err.Error(), "corrupted persisted CPA connection") {
				t.Fatalf("New() error = %v, want corrupted persisted CPA connection", err)
			}
			if _, statErr := os.Stat(dataKeyPath); !os.IsNotExist(statErr) {
				t.Fatalf("New() created replacement data key: %v", statErr)
			}
		})
	}
}

func TestPreActivateFenceFailsClosedAndReleasesTrialHoldWhenCollectorPollBlocked(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	tokenFile := filepath.Join(t.TempDir(), "launcher-token")
	if err := os.WriteFile(tokenFile, []byte("launcher-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	prevVersion := buildinfo.Version
	buildinfo.Version = "v2.0.0-beta.1"
	t.Cleanup(func() { buildinfo.Version = prevVersion })
	prevFenceTimeout := defaultPreActivateFenceTimeout
	defaultPreActivateFenceTimeout = 200 * time.Millisecond
	t.Cleanup(func() { defaultPreActivateFenceTimeout = prevFenceTimeout })

	launcherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/launcher/slot/status":
			_ = json.NewEncoder(w).Encode(updatechecksvc.LauncherSlotStatus{
				Supported:      true,
				Mode:           "docker",
				BaseVersion:    "v2.0.0-beta.1",
				BaseEpoch:      1,
				RunningVersion: "v2.0.0-beta.1",
				State:          "none",
				StagedSlots:    []string{"v2.0.0-beta.2"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(launcherSrv.Close)
	launcherClient, err := updatechecksvc.NewLauncherClient(launcherSrv.URL, tokenFile)
	if err != nil {
		t.Fatal(err)
	}

	blockedRequest := make(chan struct{})
	unblockRequest := make(chan struct{})
	queueSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/usage-queue" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		select {
		case <-blockedRequest:
		default:
			close(blockedRequest)
		}
		select {
		case <-unblockRequest:
		case <-r.Context().Done():
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(func() {
		close(unblockRequest)
		queueSrv.Close()
	})

	cfg := config.Config{
		DBPath:         dbPath,
		DataDir:        t.TempDir(),
		CollectorMode:  "http",
		PollInterval:   10 * time.Millisecond,
		CPAUpstreamURL: queueSrv.URL,
		ManagementKey:  "test-key",
	}
	manager := collector.NewManager(cfg, st)
	manager.SetHTTPClient(queueSrv.Client())
	appCtx := FromExisting(cfg, st, manager, time.Now().UnixMilli(), nil, nil, nil, "cpamp")
	appCtx.UpdateCheckService.WithLauncherClient(launcherClient).WithHostPlatform("linux", "amd64")

	runCtx, stopRun := context.WithCancel(context.Background())
	manager.Start(runCtx, collector.RuntimeConfig{
		CPAUpstreamURL: queueSrv.URL,
		ManagementKey:  "test-key",
		CollectorMode:  "http",
		PollInterval:   10 * time.Millisecond,
	})
	t.Cleanup(func() {
		stopRun()
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelStop()
		_ = manager.StopAndWait(stopCtx)
	})
	select {
	case <-blockedRequest:
	case <-time.After(3 * time.Second):
		t.Fatal("collector poll did not reach the blocked usage-queue request")
	}

	started := time.Now()
	_, err = appCtx.UpdateCheckService.ActivateSlot(context.Background(), "v2.0.0-beta.2")
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("ActivateSlot succeeded while collector poll was blocked, want bounded fence failure")
	}
	if elapsed >= defaultPreActivateFenceTimeout+2*time.Second {
		t.Fatalf("fence waited %v, want bounded failure within %v", elapsed, defaultPreActivateFenceTimeout)
	}
	if middleware.IsProcessTrialHoldActive() {
		t.Fatal("process trial hold remained active after pre-activate fence failed")
	}
}
