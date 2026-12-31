package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/cpaidentityinventory"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identitymutation"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	ports "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/ports/identitystore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/managerconfig"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

type readyAPIKeyRuntime struct{}

func (readyAPIKeyRuntime) Status(context.Context) (model.RuntimeObservedStatus, error) {
	return model.RuntimeObservedStatus{State: model.RuntimeStateReady, Identity: "runtime-1", Generation: 1}, nil
}

type unavailableAPIKeyRuntime struct{}

func (unavailableAPIKeyRuntime) Status(context.Context) (model.RuntimeObservedStatus, error) {
	return model.RuntimeObservedStatus{}, errors.New("runtime unavailable")
}

func keyHash(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func newAPIKeyProxyFixture(t *testing.T, upstreamURL, oldRaw string) (*Service, *sql.DB, *store.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-key-mutation.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SaveSetup(context.Background(), store.Setup{CPAUpstreamURL: upstreamURL, ManagementKey: "management-key"}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = st.Identities.ApplyPassiveSnapshot(context.Background(), ports.ReconcileSnapshotParams{
		RuntimeIdentity: "runtime-1", ObservedRuntimeGeneration: 1,
		APIKeys: []ports.APIKeySnapshotItem{{APIKeyHash: keyHash(oldRaw)}}, NowMS: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	mutations, err := identitymutation.NewService(identitymutation.Config{
		RuntimeObserver: readyAPIKeyRuntime{}, InventoryClient: cpaidentityinventory.New(nil, nil),
		Repository: st.Identities.(ports.MutationRepository), ProcessInstanceID: "process-A",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	svc.SetAPIKeyMutationService(mutations)
	return svc, db, st
}

func proxyAPIKeyRequest(svc *Service, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	svc.ProxyManagement(recorder, request, func(w http.ResponseWriter, status int, err error) {
		http.Error(w, err.Error(), status)
	})
	return recorder
}

func TestInspectAPIKeyMutationClassification(t *testing.T) {
	cases := []struct {
		name, method, url, body string
		want                    ports.APIKeyMutationKind
		wantErr                 bool
	}{
		{"pure rotation", http.MethodPatch, "/v0/management/api-keys", `{"old":"a","new":"b"}`, ports.APIKeyMutationRotate, false},
		{"mixed index", http.MethodPatch, "/v0/management/api-keys", `{"old":"a","new":"b","index":999,"value":"c"}`, "", true},
		{"index patch", http.MethodPatch, "/v0/management/api-keys", `{"index":0,"value":"b"}`, "", false},
		{"duplicate old", http.MethodPatch, "/v0/management/api-keys", `{"old":"a","old":"b","new":"c"}`, "", true},
		{"unknown field", http.MethodPatch, "/v0/management/api-keys", `{"old":"a","new":"b","extra":"x"}`, "", true},
		{"case variant", http.MethodPatch, "/v0/management/api-keys", `{"Old":"a","new":"b"}`, "", true},
		{"whole list", http.MethodPut, "/v0/management/api-keys", `["a","b"]`, "", false},
		{"value delete", http.MethodDelete, "/v0/management/api-keys?value=a", "", ports.APIKeyMutationDelete, false},
		{"index delete", http.MethodDelete, "/v0/management/api-keys?index=0", "", "", false},
		{"mixed delete", http.MethodDelete, "/v0/management/api-keys?index=999&value=a", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
			shape, err := inspectAPIKeyMutation(req)
			if (err != nil) != tc.wantErr || shape.kind != tc.want {
				t.Fatalf("shape=%+v err=%v want=%q", shape, err, tc.want)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil || string(body) != tc.body {
				t.Fatalf("request body was changed: %v", err)
			}
		})
	}
}

func TestAmbiguousAPIKeyMutationsNeverForward(t *testing.T) {
	var forwarded atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	svc, db, _ := newAPIKeyProxyFixture(t, upstream.URL, "old")
	requests := []*http.Request{
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"index":999,"value":"x","old":"old","new":"new"}`)),
		httptest.NewRequest(http.MethodDelete, "/v0/management/api-keys?index=999&value=old", nil),
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"a","old":"old","new":"new"}`)),
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"old","new":"new","extra":"x"}`)),
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(strings.Repeat("x", maxAPIKeyMutationInspectionBytes+1))),
	}
	for _, request := range requests {
		response := proxyAPIKeyRequest(svc, request)
		if response.Code != http.StatusConflict {
			t.Fatalf("unsafe request status=%d", response.Code)
		}
	}
	if forwarded.Load() != 0 {
		t.Fatalf("unsafe request reached CPA %d times", forwarded.Load())
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("unsafe request left intent: %d %v", pending, err)
	}
}

func TestAPIKeyRotationIntentCommittedBeforeUpstreamAndFinalized(t *testing.T) {
	const oldRaw = "secret-old-9123"
	const newRaw = "secret-new-7645"
	forwarded := make(chan struct{})
	allowForward := make(chan struct{})
	var mu sync.Mutex
	current := oldRaw
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			value := current
			mu.Unlock()
			fmt.Fprintf(w, `{"api-keys":[%q]}`, value)
		case http.MethodPatch:
			close(forwarded)
			<-allowForward
			mu.Lock()
			current = newRaw
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
	before, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(oldRaw))
	if err != nil {
		t.Fatal(err)
	}
	var capturedLog bytes.Buffer
	oldLogWriter := log.Writer()
	log.SetOutput(&capturedLog)
	defer log.SetOutput(oldLogWriter)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
			"/v0/management/api-keys", strings.NewReader(`{"old":"`+oldRaw+`","new":"`+newRaw+`"}`)))
	}()
	select {
	case <-forwarded:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream mutation did not arrive")
	}
	var oldPersisted, newPersisted string
	if err := db.QueryRow("select old_api_key_hash, new_api_key_hash from "+
		sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&oldPersisted, &newPersisted); err != nil {
		t.Fatalf("upstream proceeded without committed intent: %v", err)
	}
	if oldPersisted != keyHash(oldRaw) || newPersisted != keyHash(newRaw) {
		t.Fatal("intent did not contain expected safe hashes")
	}
	close(allowForward)
	response := <-done
	if response.Code != http.StatusOK {
		t.Fatalf("rotation status=%d body=%q", response.Code, response.Body.String())
	}
	after, binding, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(newRaw))
	if err != nil || after.ID != before.ID || after.Revision != before.Revision+1 ||
		binding.ObservedRuntimeGeneration != 1 {
		t.Fatalf("rotation state: %+v %+v %v", after, binding, err)
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("intent count=%d err=%v", pending, err)
	}
	if strings.Contains(capturedLog.String(), oldRaw) || strings.Contains(capturedLog.String(), newRaw) ||
		strings.Contains(response.Body.String(), oldRaw) || strings.Contains(response.Body.String(), newRaw) {
		t.Fatal("raw API key leaked into log or response")
	}
	var dbSeq int
	var dbName, dbPath string
	if err := db.QueryRow("pragma database_list").Scan(&dbSeq, &dbName, &dbPath); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("pragma wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dbPath, dbPath + "-wal"} {
		content, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(content, []byte(oldRaw)) || bytes.Contains(content, []byte(newRaw)) {
			t.Fatal("raw API key was persisted to SQLite")
		}
	}
}

func TestAPIKeyRotationPreflightRejectsUnsafeEvidence(t *testing.T) {
	cases := []struct {
		name string
		keys []string
	}{
		{"exact old absent", []string{"  old  "}},
		{"normalized old duplicate", []string{"old", " old "}},
		{"new already present", []string{"old", "new"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var forwarded int
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					forwarded++
					w.WriteHeader(http.StatusOK)
					return
				}
				fmt.Fprintf(w, `{"api-keys":[`)
				for i, key := range tc.keys {
					if i > 0 {
						fmt.Fprint(w, ",")
					}
					fmt.Fprintf(w, "%q", key)
				}
				fmt.Fprint(w, "]}")
			}))
			defer upstream.Close()
			svc, db, _ := newAPIKeyProxyFixture(t, upstream.URL, "old")
			response := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
				"/v0/management/api-keys", strings.NewReader(`{"old":"old","new":"new"}`)))
			if response.Code != http.StatusConflict || forwarded != 0 {
				t.Fatalf("unsafe mutation forwarded: status=%d forwarded=%d", response.Code, forwarded)
			}
			var pending int
			if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
				t.Fatalf("unsafe intent persisted: %d %v", pending, err)
			}
		})
	}
}

func TestAPIKeyRotationTransportErrorAfterCPAWriteFinalizes(t *testing.T) {
	const oldRaw, newRaw = "transport-old-secret", "transport-new-secret"
	var mu sync.Mutex
	current := oldRaw
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"api-keys":[%q]}`, current)
			return
		}
		current = newRaw
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer upstream.Close()
	svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
	before, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(oldRaw))
	if err != nil {
		t.Fatal(err)
	}
	response := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
		"/v0/management/api-keys", strings.NewReader(`{"old":"`+oldRaw+`","new":"`+newRaw+`"}`)))
	if response.Code != http.StatusBadGateway || strings.Contains(response.Body.String(), "api_key_mutation_outcome_unknown") ||
		strings.Contains(response.Body.String(), oldRaw) || strings.Contains(response.Body.String(), newRaw) {
		t.Fatalf("unsafe transport response: %d %q", response.Code, response.Body.String())
	}
	after, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(newRaw))
	if err != nil || after.ID != before.ID || after.Revision != before.Revision+1 {
		t.Fatalf("transport error lost identity: %+v %v", after, err)
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("transport error left intent: %d %v", pending, err)
	}
}

func TestAPIKeyMutationUnknownKeepsIntentAndBlocksUnsupportedOverlap(t *testing.T) {
	const oldRaw, newRaw = "secret-old-9123", "secret-new-7645"
	var mu sync.Mutex
	getCount := 0
	forwarded := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			getCount++
			count := getCount
			mu.Unlock()
			if count == 1 {
				fmt.Fprintf(w, `{"api-keys":[%q]}`, oldRaw)
			} else {
				fmt.Fprint(w, `{"api-keys":null}`)
			}
		case http.MethodPatch:
			mu.Lock()
			forwarded++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			mu.Lock()
			forwarded++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer upstream.Close()
	svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
	response := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
		"/v0/management/api-keys", strings.NewReader(`{"old":"`+oldRaw+`","new":"`+newRaw+`"}`)))
	if response.Code != http.StatusBadGateway ||
		!strings.Contains(response.Body.String(), "api_key_mutation_outcome_unknown") {
		t.Fatalf("unknown outcome response: %d %q", response.Code, response.Body.String())
	}
	mutations, err := identitymutation.NewService(identitymutation.Config{
		RuntimeObserver: unavailableAPIKeyRuntime{}, InventoryClient: cpaidentityinventory.New(nil, nil),
		Repository: st.Identities.(ports.MutationRepository), ProcessInstanceID: "process-A",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetAPIKeyMutationService(mutations)
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPut, "/v0/management/api-keys", strings.NewReader(`["another"]`)),
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"index":0,"value":"another"}`)),
		httptest.NewRequest(http.MethodDelete, "/v0/management/api-keys?index=0", nil),
	} {
		response := proxyAPIKeyRequest(svc, request)
		if response.Code != http.StatusConflict {
			t.Fatalf("overlap %s status=%d", request.Method, response.Code)
		}
	}
	mu.Lock()
	count := forwarded
	mu.Unlock()
	if count != 1 {
		t.Fatalf("overlap reached upstream: %d", count)
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("unknown intent lost: %d %v", pending, err)
	}
	if strings.Contains(response.Body.String(), oldRaw) || strings.Contains(response.Body.String(), newRaw) {
		t.Fatal("unknown outcome exposed raw key")
	}
	_, err = st.Identities.ApplyPassiveSnapshot(context.Background(), ports.ReconcileSnapshotParams{
		RuntimeIdentity: "runtime-1", ObservedRuntimeGeneration: 2, ProcessInstanceID: "process-B",
		CaptureStartedAtMS: time.Now().UnixMilli() + 1, NowMS: time.Now().UnixMilli() + 2,
		APIKeys: []ports.APIKeySnapshotItem{{APIKeyHash: keyHash(newRaw)}},
	})
	if err != nil {
		t.Fatalf("crash recovery from unknown: %v", err)
	}
}

func TestAPIKeyDeleteByValueSupersedes(t *testing.T) {
	const oldRaw = "delete-secret-5682"
	var mu sync.Mutex
	current := oldRaw
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if current == "" {
				fmt.Fprint(w, `{"api-keys":[]}`)
			} else {
				fmt.Fprintf(w, `{"api-keys":[%q]}`, current)
			}
		case http.MethodDelete:
			current = ""
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
	before, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(oldRaw))
	if err != nil {
		t.Fatal(err)
	}
	response := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodDelete,
		"/v0/management/api-keys?value="+oldRaw, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%q", response.Code, response.Body.String())
	}
	after, err := st.Identities.LoadAPIKeyByID(context.Background(), before.ID)
	if err != nil || after.Revision != before.Revision+1 || after.Lifecycle != "superseded" {
		t.Fatalf("delete final state: %+v %v", after, err)
	}
	var retiredAt sql.NullInt64
	if err := db.QueryRow("select retired_at_ms from gateway_api_key_source_bindings where api_key_hash = ?", keyHash(oldRaw)).Scan(&retiredAt); err != nil ||
		!retiredAt.Valid {
		t.Fatalf("deleted binding not retired: %+v %v", retiredAt, err)
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("delete intent remains: %d %v", pending, err)
	}
}

func TestRepresentationOnlyAndUnsupportedFormsRemainTransportOnly(t *testing.T) {
	const oldRaw = "  source-key  "
	var mu sync.Mutex
	forwarded := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			t.Error("transport-only mutation unexpectedly fetched API-key preflight")
		}
		forwarded++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
	mutations, err := identitymutation.NewService(identitymutation.Config{
		RuntimeObserver: unavailableAPIKeyRuntime{}, InventoryClient: cpaidentityinventory.New(nil, nil),
		Repository: st.Identities.(ports.MutationRepository), ProcessInstanceID: "process-A",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetAPIKeyMutationService(mutations)
	before, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash(oldRaw))
	if err != nil {
		t.Fatal(err)
	}
	requests := []*http.Request{
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"  source-key  ","new":"source-key"}`)),
		httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"index":0,"value":"x"}`)),
		httptest.NewRequest(http.MethodPut, "/v0/management/api-keys", strings.NewReader(`["x"]`)),
		httptest.NewRequest(http.MethodDelete, "/v0/management/api-keys?index=0", nil),
	}
	for _, request := range requests {
		response := proxyAPIKeyRequest(svc, request)
		if response.Code != http.StatusOK {
			t.Fatalf("transport-only status=%d body=%q", response.Code, response.Body.String())
		}
	}
	mu.Lock()
	count := forwarded
	mu.Unlock()
	if count != len(requests) {
		t.Fatalf("forwarded=%d want=%d", count, len(requests))
	}
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("transport-only forms created intent: %d %v", pending, err)
	}
	after, err := st.Identities.LoadAPIKeyByID(context.Background(), before.ID)
	if err != nil || after != before {
		t.Fatalf("transport-only form mutated Canonical identity: %+v %v", after, err)
	}
}

func TestExternalAPIKeyProxyKeepsTransportWithoutCanonicalIntent(t *testing.T) {
	var forwarded atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	dbPath := filepath.Join(t.TempDir(), "external.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveSetup(context.Background(), store.Setup{CPAUpstreamURL: upstream.URL, ManagementKey: "management-key"}); err != nil {
		t.Fatal(err)
	}
	svc := New(managerconfig.New(config.Config{}, st, nil), st)
	response := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
		"/v0/management/api-keys", strings.NewReader(`{"old":"old","new":"new"}`)))
	if response.Code != http.StatusOK || !forwarded.Load() {
		t.Fatalf("External transport changed: status=%d forwarded=%v", response.Code, forwarded.Load())
	}
	db, err := sqlite.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var pending int
	if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("External created Canonical intent: %d %v", pending, err)
	}
}

func TestConfigYAMLWriteGuardedByAPIKeyMutationLockAndPendingIntent(t *testing.T) {
	t.Run("pending_intent_rejects_put_config_yaml_with_409", func(t *testing.T) {
		const oldRaw, newRaw = "secret-old-cfg-1", "secret-new-cfg-2"
		var mu sync.Mutex
		getCount := 0
		var putHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet:
				mu.Lock()
				getCount++
				count := getCount
				mu.Unlock()
				if count == 1 {
					fmt.Fprintf(w, `{"api-keys":[%q]}`, oldRaw)
				} else {
					fmt.Fprint(w, `{"api-keys":null}`)
				}
			case http.MethodPatch:
				w.WriteHeader(http.StatusOK)
			case http.MethodPut:
				putHits.Add(1)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)

		svc, _, _ := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
		// Leave an unresolved API-key mutation intent pending.
		resp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
			"/v0/management/api-keys", strings.NewReader(`{"old":"`+oldRaw+`","new":"`+newRaw+`"}`)))
		if resp.Code != http.StatusBadGateway {
			t.Fatalf("initial unknown rotation status=%d body=%q, want 502", resp.Code, resp.Body.String())
		}

		for _, target := range []string{"/v0/management/config.yaml", "/v0/management/CONFIG.YAML"} {
			putReq := httptest.NewRequest(http.MethodPut, target, strings.NewReader("api-keys:\n  - sk-new\n"))
			putResp := proxyAPIKeyRequest(svc, putReq)
			if putResp.Code != http.StatusConflict {
				t.Fatalf("PUT %s status=%d body=%q, want 409", target, putResp.Code, putResp.Body.String())
			}
		}
		if putHits.Load() != 0 {
			t.Fatalf("PUT config.yaml reached upstream %d times while intent pending", putHits.Load())
		}
	})

	t.Run("put_config_yaml_serializes_behind_active_api_key_mutation_lock", func(t *testing.T) {
		const oldRaw, newRaw = "secret-old-ser-1", "secret-new-ser-2"
		patchStarted := make(chan struct{})
		allowPatch := make(chan struct{})
		putArrived := make(chan struct{})
		var mu sync.Mutex
		current := oldRaw
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/api-keys":
				mu.Lock()
				val := current
				mu.Unlock()
				fmt.Fprintf(w, `{"api-keys":[%q]}`, val)
			case r.Method == http.MethodPatch && r.URL.Path == "/v0/management/api-keys":
				close(patchStarted)
				<-allowPatch
				mu.Lock()
				current = newRaw
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodPut && r.URL.Path == "/v0/management/config.yaml":
				close(putArrived)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)

		svc, _, _ := newAPIKeyProxyFixture(t, upstream.URL, oldRaw)
		patchDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			patchDone <- proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch,
				"/v0/management/api-keys", strings.NewReader(`{"old":"`+oldRaw+`","new":"`+newRaw+`"}`)))
		}()
		<-patchStarted

		putDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			putDone <- proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPut,
				"/v0/management/config.yaml", strings.NewReader("port: 8317\n")))
		}()

		select {
		case <-putArrived:
			t.Fatal("PUT /v0/management/config.yaml reached CPA concurrently while apiKeyMutationMu was held")
		case <-time.After(120 * time.Millisecond):
		}

		close(allowPatch)
		if got := (<-patchDone).Code; got != http.StatusOK {
			t.Fatalf("PATCH api-keys status=%d, want 200", got)
		}
		if got := (<-putDone).Code; got != http.StatusOK {
			t.Fatalf("PUT config.yaml status=%d, want 200", got)
		}
	})

	t.Run("non_identity_content_encoding_rejected_with_415_and_patch_clears_trailers", func(t *testing.T) {
		var upstreamHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(upstream.Close)

		svc, _, _ := newAPIKeyProxyFixture(t, upstream.URL, "sk-old")
		for _, tc := range []struct {
			method string
			target string
			body   string
		}{
			{http.MethodPut, "/v0/management/config.yaml", "port: 8317\n"},
			{http.MethodPut, "/v0/management/api-keys", `["sk-a"]`},
			{http.MethodPatch, "/v0/management/api-keys", `{"old":"sk-old","new":"sk-new"}`},
			{http.MethodDelete, "/v0/management/api-keys?value=sk-old", ""},
		} {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			req.Header.Set("Content-Encoding", "gzip")
			resp := proxyAPIKeyRequest(svc, req)
			if resp.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("%s %s with gzip status=%d body=%q, want 415", tc.method, tc.target, resp.Code, resp.Body.String())
			}
		}
		if upstreamHits.Load() != 0 {
			t.Fatalf("encoded API-key/config mutation reached upstream %d times", upstreamHits.Load())
		}

		patchReq := httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"sk-old","new":"sk-new"}`))
		patchReq.Header.Set("Trailer", "X-Custom-Trailer")
		patchReq.Header.Set("Transfer-Encoding", "chunked")
		patchReq.TransferEncoding = []string{"chunked"}
		patchReq.Trailer = http.Header{"X-Custom-Trailer": []string{"val"}}
		patchReq.ContentLength = -1
		shape, err := inspectAPIKeyMutation(patchReq)
		if err != nil || shape.kind != ports.APIKeyMutationRotate {
			t.Fatalf("inspectAPIKeyMutation shape=%+v err=%v", shape, err)
		}
		if patchReq.Trailer != nil || patchReq.TransferEncoding != nil ||
			patchReq.Header.Get("Trailer") != "" || patchReq.Header.Get("Transfer-Encoding") != "" ||
			patchReq.ContentLength != int64(len(`{"old":"sk-old","new":"sk-new"}`)) {
			t.Fatalf("expected trailers/chunking cleared and exact ContentLength: cl=%d te=%v tr=%v hdr=%v",
				patchReq.ContentLength, patchReq.TransferEncoding, patchReq.Trailer, patchReq.Header)
		}
	})
}

func TestV8APIKeyAndConfigMutationParity(t *testing.T) {
	t.Run("isAPIKeyMutationRequest_enforces_v8_route_semantics", func(t *testing.T) {
		for _, tc := range []struct {
			method string
			target string
			want   bool
		}{
			{http.MethodPut, "/v8/management/config/access/api-keys", true},
			{http.MethodPatch, "/v8/management/config/access/api-keys", false},
			{http.MethodDelete, "/v8/management/config/access/api-keys?value=sk-old", false},
			{http.MethodGet, "/v8/management/config/access/api-keys", false},
			{http.MethodPut, "/v8/management/config.yaml", true},
			{http.MethodGet, "/v8/management/config.yaml", false},
			{http.MethodPut, "/v8/management/config", true},
			{http.MethodPatch, "/v8/management/config", true},
			{http.MethodDelete, "/v8/management/config", true},
			{http.MethodGet, "/v8/management/config", false},
		} {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if got := isAPIKeyMutationRequest(req); got != tc.want {
				t.Fatalf("isAPIKeyMutationRequest(%s %s) = %v, want %v", tc.method, tc.target, got, tc.want)
			}
		}
	})

	t.Run("v8_access_api_keys_put_validates_string_array_and_rejects_patch_delete_405", func(t *testing.T) {
		var upstreamCalls atomic.Int32
		var lastPutBody string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			if r.Method == http.MethodPut && r.URL.Path == "/v8/management/config/access/api-keys" {
				raw, _ := io.ReadAll(r.Body)
				lastPutBody = string(raw)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer upstream.Close()

		svc, _, _ := newAPIKeyProxyFixture(t, upstream.URL, "sk-old")

		// PATCH and DELETE are rejected with 405 before upstream (no v0 single-key mutation on v8 leaf).
		for _, method := range []string{http.MethodPatch, http.MethodDelete} {
			before := upstreamCalls.Load()
			req := httptest.NewRequest(method, "/v8/management/config/access/api-keys", strings.NewReader(`{"old":"sk-old","new":"sk-new"}`))
			resp := proxyAPIKeyRequest(svc, req)
			if resp.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s /v8/management/config/access/api-keys = %d, want 405 (body=%s)", method, resp.Code, resp.Body.String())
			}
			if upstreamCalls.Load() != before {
				t.Fatalf("%s /v8/management/config/access/api-keys reached upstream", method)
			}
		}

		// Non-array, non-string, malformed, or empty PUT payloads fail closed (409) before upstream.
		for _, badBody := range []string{
			`{"old":"sk-old","new":"sk-new"}`,
			`null`,
			`"sk-1"`,
			`123`,
			`["sk-1",123]`,
			`["sk-1",null]`,
			`["sk-1"`,
			`["sk-1"] trailing`,
			``,
		} {
			before := upstreamCalls.Load()
			resp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(badBody)))
			if resp.Code != http.StatusConflict {
				t.Fatalf("PUT invalid body %q = %d, want 409 (body=%s)", badBody, resp.Code, resp.Body.String())
			}
			if upstreamCalls.Load() != before {
				t.Fatalf("PUT invalid body %q reached upstream", badBody)
			}
		}

		// Compressed PUT fails with 415 before upstream.
		gzipPut := httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(`["sk-new"]`))
		gzipPut.Header.Set("Content-Encoding", "gzip")
		if resp := proxyAPIKeyRequest(svc, gzipPut); resp.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("gzip PUT /v8/management/config/access/api-keys = %d, want 415", resp.Code)
		}

		// Valid whole-array PUT (including empty array []) forwards cleanly and preserves body.
		for _, validBody := range []string{`["k1","k2"]`, `[]`} {
			resp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(validBody)))
			if resp.Code != http.StatusOK {
				t.Fatalf("PUT %s = %d body=%s", validBody, resp.Code, resp.Body.String())
			}
			if lastPutBody != validBody {
				t.Fatalf("forwarded body = %q, want %q", lastPutBody, validBody)
			}
		}
	})

	t.Run("v8_inventory_null_empty_vs_malformed_and_corroboration_fail_closed", func(t *testing.T) {
		var mu sync.Mutex
		keys := []string{"sk-old"}
		inventoryMode := "normal" // "normal", "null", "malformed_json", "bad_omitted_corroboration"
		postMutationCalls := 0
		var putYAMLCount atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v0/management/api-keys":
				http.NotFound(w, r)
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config/access/api-keys":
				mu.Lock()
				snapshot := append([]string(nil), keys...)
				mode := inventoryMode
				if mode != "normal" {
					postMutationCalls++
				}
				callNum := postMutationCalls
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-CPA-Version", "8.1.29")
				if mode == "null" && callNum >= 2 {
					_, _ = w.Write([]byte(`null`))
					return
				}
				if mode == "malformed_json" && callNum >= 2 {
					_, _ = w.Write([]byte(`{"unexpected":true}`))
					return
				}
				if mode == "bad_omitted_corroboration" && callNum >= 2 {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"not_found"}`))
					return
				}
				encoded, _ := jsonStringArray(snapshot)
				_, _ = w.Write(encoded)
			case r.Method == http.MethodGet && r.URL.Path == "/v8/management/config":
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-CPA-Version", "8.1.29")
				// Missing strict integer config-version: 8 -> A1 corroboration fails closed.
				_, _ = w.Write([]byte(`{"config-version":"8"}`))
			case r.Method == http.MethodPatch && r.URL.Path == "/v0/management/api-keys":
				mu.Lock()
				if inventoryMode == "normal" {
					keys = []string{"sk-new"}
				}
				mu.Unlock()
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			case r.Method == http.MethodDelete && r.URL.Path == "/v0/management/api-keys":
				mu.Lock()
				keys = nil
				mu.Unlock()
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			case r.Method == http.MethodPut && r.URL.Path == "/v8/management/config/access/api-keys":
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			case r.Method == http.MethodPut && r.URL.Path == "/v8/management/config.yaml":
				putYAMLCount.Add(1)
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()

		svc, db, st := newAPIKeyProxyFixture(t, upstream.URL, "sk-old")

		// v0 PATCH rotates key and A1 cpaidentityinventory reads v8 /config/access/api-keys cleanly.
		patchResp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"sk-old","new":"sk-new"}`)))
		if patchResp.Code != http.StatusOK {
			t.Fatalf("PATCH /v0/management/api-keys = %d body=%s", patchResp.Code, patchResp.Body.String())
		}
		if _, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash("sk-old")); err == nil {
			t.Fatal("expected sk-old to no longer be active after v8-observed PATCH")
		}
		if after, _, err := st.Identities.FindActiveAPIKeyBySource(context.Background(), "runtime-1", keyHash("sk-new")); err != nil || after.Revision < 2 {
			t.Fatalf("expected sk-new active after v8-observed PATCH, got %+v err=%v", after, err)
		}

		// Valid JSON `null` from v8 /config/access/api-keys means empty list [] (NOT corrupt):
		// deleting the last key resolves cleanly without leaving a pending intent.
		mu.Lock()
		inventoryMode = "null"
		postMutationCalls = 0
		mu.Unlock()
		delResp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodDelete, "/v0/management/api-keys?value=sk-new", nil))
		if delResp.Code != http.StatusOK {
			t.Fatalf("DELETE with valid v8 null inventory = %d body=%s", delResp.Code, delResp.Body.String())
		}
		var pending int
		if err := db.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pending); err != nil || pending != 0 {
			t.Fatalf("pending intents after valid null inventory = %d, err = %v", pending, err)
		}

		// Whole-array PUT /v8/management/config/access/api-keys and PUT /v8/management/config.yaml succeed while idle.
		if resp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(`["sk-put"]`))); resp.Code != http.StatusOK {
			t.Fatalf("PUT /v8/management/config/access/api-keys = %d body=%s", resp.Code, resp.Body.String())
		}
		if resp := proxyAPIKeyRequest(svc, httptest.NewRequest(http.MethodPut, "/v8/management/config.yaml", strings.NewReader("access:\n  api-keys:\n    - sk-put\n"))); resp.Code != http.StatusOK || putYAMLCount.Load() != 1 {
			t.Fatalf("PUT /v8/management/config.yaml status=%d count=%d body=%s", resp.Code, putYAMLCount.Load(), resp.Body.String())
		}

		// Malformed non-array JSON AND invalid omitted-leaf corroboration both fail closed (502),
		// leaving a durable pending intent that blocks overlapping v8 config.yaml / access/api-keys PUTs with 409.
		for _, failMode := range []string{"malformed_json", "bad_omitted_corroboration"} {
			t.Run(failMode, func(t *testing.T) {
				svcCase, dbCase, _ := newAPIKeyProxyFixture(t, upstream.URL, "sk-case")
				mu.Lock()
				keys = []string{"sk-case"}
				inventoryMode = failMode
				postMutationCalls = 0
				mu.Unlock()

				unknownResp := proxyAPIKeyRequest(svcCase, httptest.NewRequest(http.MethodPatch, "/v0/management/api-keys", strings.NewReader(`{"old":"sk-case","new":"sk-fail"}`)))
				if unknownResp.Code != http.StatusBadGateway {
					t.Fatalf("expected 502 on %s post-mutation v8 verification, got %d body=%s", failMode, unknownResp.Code, unknownResp.Body.String())
				}
				var pendingCase int
				if err := dbCase.QueryRow("select count(*) from " + sqlite.GatewayAPIKeyMutationIntentsTable).Scan(&pendingCase); err != nil || pendingCase != 1 {
					t.Fatalf("pending intents = %d, err = %v", pendingCase, err)
				}
				if resp := proxyAPIKeyRequest(svcCase, httptest.NewRequest(http.MethodPut, "/v8/management/config.yaml", strings.NewReader("port: 8317\n"))); resp.Code != http.StatusConflict {
					t.Fatalf("PUT /v8/management/config.yaml with pending intent = %d, want 409", resp.Code)
				}
				if resp := proxyAPIKeyRequest(svcCase, httptest.NewRequest(http.MethodPut, "/v8/management/config/access/api-keys", strings.NewReader(`["sk-a"]`))); resp.Code != http.StatusConflict {
					t.Fatalf("PUT /v8/management/config/access/api-keys with pending intent = %d, want 409", resp.Code)
				}
			})
		}
	})
}

func jsonStringArray(items []string) ([]byte, error) {
	if len(items) == 0 {
		return []byte(`[]`), nil
	}
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = fmt.Sprintf("%q", item)
	}
	return []byte("[" + strings.Join(quoted, ",") + "]"), nil
}
