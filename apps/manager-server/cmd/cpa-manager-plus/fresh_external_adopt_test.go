package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adaptersqliteidentityprojection "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityprojection"
	usageadapter "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/adapters/sqlite/identityusage"
	usageapp "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/application/identityusage"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/domain/bootstrap"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/httpapi"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/modelprice"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/cpa"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/fresh"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/freshkeyapply"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/legacypreflight"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/usage"
)

// freshExternalAdoptApp builds a committed External Fresh application wired to
// one stateful user CPA. The CPA tracks api-keys PUTs so the test proves the
// adopt path never writes it.
func freshExternalAdoptApp(t *testing.T, cpaKeys ...string) (*freshApplication, *statefulExternalCPA, *atomic.Int32) {
	app, extCPA, puts, _ := freshExternalAdoptAppDB(t, cpaKeys...)
	return app, extCPA, puts
}

func freshExternalAdoptAppDB(t *testing.T, cpaKeys ...string) (*freshApplication, *statefulExternalCPA, *atomic.Int32, *sql.DB) {
	t.Helper()
	extMgmt := strings.Repeat("cd", 32)
	extCPA := newStatefulExternalCPA(t, extMgmt)
	extCPA.mu.Lock()
	extCPA.clientKeys = append([]string(nil), cpaKeys...)
	extCPA.mu.Unlock()
	// Count every PUT to the CPA so the adopt route can prove zero writes.
	puts := &atomic.Int32{}
	inner := extCPA.server.Config.Handler
	extCPA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/api-keys") {
			puts.Add(1)
		}
		inner.ServeHTTP(w, r)
	})

	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "manager.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	app := newFreshApplication(opened, config.Config{}, nil)
	baseURL, err := cpa.NormalizeV8BaseURL(extCPA.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	protected, err := app.protector.ProtectString(extMgmt)
	if err != nil {
		t.Fatal(err)
	}
	op := opened.Record.Operation
	if _, err := app.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = op.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/cpamp-admin"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		r.Operation.Strategy = bootstrap.FreshStrategyCheckpoint{
			Strategy:         bootstrap.ConnectExternal,
			Stage:            "committed",
			TargetIdentity:   freshkeyapply.ExternalIdentity(baseURL),
			TargetGeneration: 1,
		}
		r.Operation.ProductComplete = true
		r.Connection = &model.ManagerCPAConnectionConfig{CPABaseURL: baseURL, ManagementKey: protected}
		return nil
	}); err != nil {
		t.Fatalf("commit external strategy: %v", err)
	}
	app.externalSource = externalInstallSource(app.store, app.protector)
	app.keyApply = freshkeyapply.NewExternal(app.keyRepo, app.keys, func(ctx context.Context) (freshkeyapply.ExternalInstall, error) {
		return app.externalSource(ctx)
	})
	app.keyApply.SetExternalCommitFence(freshExternalCommitFence(freshStoreView{app: app}))
	return app, extCPA, puts, opened.DB
}

func TestFreshExternalAdoptExternalRouteContract(t *testing.T) {
	adoptableOne := "user-external-key-one"
	adoptableTwo := "user-external-key-two"
	app, extCPA, puts := freshExternalAdoptApp(t, adoptableOne, adoptableTwo)
	// The admin secret itself is carried by the user's CPA; it must be skipped.
	extCPA.mu.Lock()
	extCPA.clientKeys = append(extCPA.clientKeys, strategyTestAdmin)
	extCPA.mu.Unlock()

	// Every request goes through the real canonical Admin verifier.
	call := func(method, resource, token, body, contentType string) *httptest.ResponseRecorder {
		t.Helper()
		var reader *strings.Reader
		if body == "" {
			reader = strings.NewReader("")
		} else {
			reader = strings.NewReader(body)
		}
		request := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+""+resource, reader)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		httpapi.InitialFullWebHandler(currentInstallControlPrefix, http.HandlerFunc(app.canonicalAPI)).ServeHTTP(response, request)
		return response
	}

	// Unauthorized is refused before the route body is reachable.
	for _, token := range []string{"", "wrong-admin"} {
		if got := call(http.MethodPost, "api-keys/adopt-external", token, "{}", "application/json"); got.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized adopt = %d, want 401", got.Code)
		}
	}
	// Non-POST is 405 with Allow: POST.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		got := call(method, "api-keys/adopt-external", strategyTestAdmin, "", "")
		if got.Code != http.StatusMethodNotAllowed || got.Header().Get("Allow") != "POST" {
			t.Fatalf("%s adopt = %d allow=%q, want 405 POST", method, got.Code, got.Header().Get("Allow"))
		}
	}
	// Content-Type gate and strict empty object.
	if got := call(http.MethodPost, "api-keys/adopt-external", strategyTestAdmin, "{}", "text/plain"); got.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content-type adopt = %d, want 415", got.Code)
	}
	for _, body := range []string{`{"unexpected":true}`, `[]`, `null`, `{} {}`, ``} {
		if got := call(http.MethodPost, "api-keys/adopt-external", strategyTestAdmin, body, "application/json"); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid body %q = %d, want 400", body, got.Code)
		}
	}

	// GET api-keys reports the unmanaged summary with masked previews and no plaintext.
	listed := call(http.MethodGet, "api-keys", strategyTestAdmin, "", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET api-keys = %d %s", listed.Code, listed.Body.String())
	}
	body := listed.Body.String()
	for _, secret := range []string{adoptableOne, adoptableTwo, strategyTestAdmin} {
		if strings.Contains(body, secret) {
			t.Fatalf("GET api-keys leaked plaintext %q", secret)
		}
	}
	var listPayload struct {
		Keys              []map[string]any `json:"keys"`
		ExternalUnmanaged *struct {
			AdoptableCount       int      `json:"adoptableCount"`
			Previews             []string `json:"previews"`
			SkippedAdminKeyCount int      `json:"skippedAdminKeyCount,omitempty"`
		} `json:"externalUnmanaged"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	if listPayload.ExternalUnmanaged == nil || listPayload.ExternalUnmanaged.AdoptableCount != 2 ||
		len(listPayload.ExternalUnmanaged.Previews) != 2 || listPayload.ExternalUnmanaged.SkippedAdminKeyCount != 1 {
		t.Fatalf("externalUnmanaged = %+v", listPayload.ExternalUnmanaged)
	}

	// POST adopt registers the two adoptable keys locally, skips the admin key,
	// and never writes the user's CPA.
	adopted := call(http.MethodPost, "api-keys/adopt-external", strategyTestAdmin, `{}`, "application/json")
	if adopted.Code != http.StatusOK {
		t.Fatalf("POST adopt = %d %s", adopted.Code, adopted.Body.String())
	}
	if strings.Contains(adopted.Body.String(), adoptableOne) || strings.Contains(adopted.Body.String(), adoptableTwo) {
		t.Fatal("adopt response leaked plaintext")
	}
	var adoptResult freshkeyapply.ExternalAdoptResult
	if err := json.Unmarshal(adopted.Body.Bytes(), &adoptResult); err != nil {
		t.Fatal(err)
	}
	if adoptResult.AdoptedCount != 2 || adoptResult.SkippedAdminKeyCount != 1 || adoptResult.AlreadyManagedCount != 0 {
		t.Fatalf("adopt result = %+v", adoptResult)
	}
	if puts.Load() != 0 {
		t.Fatalf("adopt wrote the user's CPA %d times, want 0", puts.Load())
	}

	// The second call is idempotent: 0 adopted, 2 already managed.
	again := call(http.MethodPost, "api-keys/adopt-external", strategyTestAdmin, `{}`, "application/json")
	if again.Code != http.StatusOK {
		t.Fatalf("second adopt = %d %s", again.Code, again.Body.String())
	}
	var againResult freshkeyapply.ExternalAdoptResult
	if err := json.Unmarshal(again.Body.Bytes(), &againResult); err != nil {
		t.Fatal(err)
	}
	if againResult.AdoptedCount != 0 || againResult.AlreadyManagedCount != 2 {
		t.Fatalf("second adopt = %+v, want 0 adopted / 2 already managed", againResult)
	}
	if puts.Load() != 0 {
		t.Fatalf("idempotent adopt wrote the user's CPA %d times", puts.Load())
	}

	// The list now shows two adopted keys with Origin: adopted and effective
	// observation, and the unmanaged summary disappears.
	afterList := call(http.MethodGet, "api-keys", strategyTestAdmin, "", "")
	if afterList.Code != http.StatusOK {
		t.Fatalf("GET api-keys after adopt = %d", afterList.Code)
	}
	var afterPayload struct {
		Keys []struct {
			Origin        string `json:"origin"`
			RuntimeState  string `json:"runtimeState"`
			MaskedPreview string `json:"maskedPreview"`
		} `json:"keys"`
		ExternalUnmanaged *struct {
			AdoptableCount       int `json:"adoptableCount"`
			SkippedAdminKeyCount int `json:"skippedAdminKeyCount"`
		} `json:"externalUnmanaged"`
	}
	if err := json.Unmarshal(afterList.Body.Bytes(), &afterPayload); err != nil {
		t.Fatal(err)
	}
	if len(afterPayload.Keys) != 2 {
		t.Fatalf("adopted keys = %d, want 2", len(afterPayload.Keys))
	}
	// The adoptable count is now zero; only the skipped admin-key notice remains.
	if afterPayload.ExternalUnmanaged == nil || afterPayload.ExternalUnmanaged.AdoptableCount != 0 ||
		afterPayload.ExternalUnmanaged.SkippedAdminKeyCount != 1 {
		t.Fatalf("post-adopt summary = %+v, want adoptable=0 adminSkipped=1", afterPayload.ExternalUnmanaged)
	}
	for _, key := range afterPayload.Keys {
		if key.Origin != "adopted" || key.RuntimeState != "effective_observed" {
			t.Fatalf("adopted key = %+v, want origin=adopted runtimeState=effective_observed", key)
		}
	}
}

// A non-External installation (Managed) refuses the adopt route with 409 before
// any method or body gate: the route is External-only.
func TestFreshManagedRefusesAdoptExternalRoute(t *testing.T) {
	paths := legacypreflight.DefaultPaths(filepath.Join(t.TempDir(), "manager.sqlite"))
	paths.Config = filepath.Join(filepath.Dir(paths.Database), "config.json")
	opened, err := fresh.Open(t.Context(), paths, fresh.OpenOptions{Initialize: true, AdminKey: strategyTestAdmin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	app := newFreshApplication(opened, config.Config{}, nil)
	op := opened.Record.Operation
	if _, err := app.store.Update(t.Context(), op.Identity, op.Revision, func(r *freshstore.Record) error {
		r.Operation.Routing.OperationID = op.Identity.OperationID
		r.Operation.Routing.Revision = 1
		r.Operation.Routing.Target = "/cpamp-admin"
		r.Operation.Routing.Stage = bootstrap.PrefixCommitted
		r.Operation.Routing.Committed = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", nil)
		req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
		rec := httptest.NewRecorder()
		httpapi.InitialFullWebHandler(currentInstallControlPrefix, http.HandlerFunc(app.canonicalAPI)).ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
			t.Fatalf("managed %s adopt-external = %d allow=%q, want 405 POST", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	request := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
	response := httptest.NewRecorder()
	httpapi.InitialFullWebHandler(currentInstallControlPrefix, http.HandlerFunc(app.canonicalAPI)).ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("managed adopt-external = %d %s, want 409", response.Code, response.Body.String())
	}
}

// Between the External snapshot and the local registration the committed target
// moves; the adopt fails closed with the typed target-moved blocker and writes
// nothing to the workspace or the CPA.
func TestFreshExternalAdoptFailsClosedWhenTargetMoves(t *testing.T) {
	adoptable := "user-external-key-move"
	app, extCPA, puts, db := freshExternalAdoptAppDB(t, adoptable)
	var snapshotServed atomic.Bool
	// Hook the CPA so the committed Fresh record moves right after GET /api-keys
	// serves the snapshot.
	inner := extCPA.server.Config.Handler
	extCPA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r)
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/api-keys") {
			snapshotServed.Store(true)
			if err := moveFreshExternalTarget(db, "https://moved-target.example"); err != nil {
				t.Errorf("move Fresh target: %v", err)
				return
			}
		}
	})
	request := httptest.NewRequest(http.MethodPost, currentInstallManagementAPIV2Prefix+"api-keys/adopt-external", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
	response := httptest.NewRecorder()
	httpapi.InitialFullWebHandler(currentInstallControlPrefix, http.HandlerFunc(app.canonicalAPI)).ServeHTTP(response, request)
	if !snapshotServed.Load() {
		t.Fatal("the External snapshot was never served")
	}
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "external_target_moved") {
		t.Fatalf("target-move adopt = %d %s, want 409 external_target_moved", response.Code, response.Body.String())
	}
	if puts.Load() != 0 {
		t.Fatalf("target-move adopt wrote the user's CPA %d times", puts.Load())
	}
	listed, listErr := app.keys.List(t.Context())
	if listErr != nil || len(listed) != 0 {
		t.Fatalf("keys after target-move adopt = %#v %v, want none", listed, listErr)
	}
}

// moveFreshExternalTarget rewrites the committed Fresh connection and strategy
// target to a self-consistent moved URL, simulating a concurrent reconnect that
// lands between the snapshot and the registration commit.
func moveFreshExternalTarget(db *sql.DB, movedURL string) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var rawOp, rawCfg string
	if err := tx.QueryRowContext(ctx, `select value from settings where key='fresh_operation_v1'`).Scan(&rawOp); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `select value from settings where key='manager_config_v1'`).Scan(&rawCfg); err != nil {
		return err
	}
	var op map[string]any
	if err := json.Unmarshal([]byte(rawOp), &op); err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(rawCfg), &cfg); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(movedURL))
	movedIdentity := "external:sha256:" + hex.EncodeToString(sum[:])
	strategy, ok := op["strategy"].(map[string]any)
	if !ok {
		return sql.ErrNoRows
	}
	strategy["targetIdentity"] = movedIdentity
	conn, ok := cfg["cpaConnection"].(map[string]any)
	if !ok {
		return sql.ErrNoRows
	}
	conn["cpaBaseUrl"] = movedURL
	nextOp, err := json.Marshal(op)
	if err != nil {
		return err
	}
	nextCfg, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update settings set value=? where key='fresh_operation_v1'`, string(nextOp)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `update settings set value=? where key='manager_config_v1'`, string(nextCfg)); err != nil {
		return err
	}
	return tx.Commit()
}

func TestFreshExternalAdoptAfterRawArchiveRecoversUsage(t *testing.T) {
	survivor, oldSecret, newSecret := "cpamp_sk_"+strings.Repeat("a", 64),
		"cpamp_sk_"+strings.Repeat("b", 64), "cpamp_sk_"+strings.Repeat("c", 64)
	app, extCPA, puts, db := freshExternalAdoptAppDB(t, survivor, oldSecret)
	// Use deterministic clock and explicit collection start so HTTP coverage
	// checks never race with background collector startup or wall-clock drift.
	app.cfg.CollectorMode = "http"
	quietProjection(app)
	app.runCtx = t.Context()
	app.legacyCollector.Start(t.Context(), model.ManagerConfig{CPAConnection: model.ManagerCPAConnectionConfig{CPABaseURL: extCPA.server.URL, ManagementKey: strings.Repeat("cd", 32)}, Collector: model.ManagerCollectorConfig{CollectorMode: "http"}})
	t.Cleanup(func() { _ = app.legacyCollector.Stop(context.Background()) })
	const (
		preArchiveMS = int64(1_700_000_001_000)
		archivedMS   = int64(1_700_000_002_000)
	)
	if _, err := db.Exec(`insert into settings(key, value, updated_at_ms) values(?, ?, ?) on conflict(key) do update set value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
		sqliterepo.FreshUsageCollectionStartedAtMSKey, strconv.FormatInt(preArchiveMS, 10), preArchiveMS); err != nil {
		t.Fatal(err)
	}
	// Keep one unrelated adopted key through archive verification and replay.
	local := store.New(db, app.protector)
	survivorRecords, err := app.keys.PrepareAdopted([]string{survivor})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.keyRepo.StageAdopted(t.Context(), survivorRecords, "runtime-preserved"); err != nil {
		t.Fatal(err)
	}
	var survivorID string
	if err := db.QueryRow(`select api_key_id from fresh_client_api_keys where secret_hash = ?`,
		sha256Hex(survivor)).Scan(&survivorID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update gateway_api_key_source_bindings set first_seen_at_ms = ? where api_key_id = ?`,
		preArchiveMS, survivorID); err != nil {
		t.Fatal(err)
	}
	eventID := func(ev usage.Event) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRow(`select id from usage_events where event_hash = ?`, ev.EventHash).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertRaw := func(key, requestID, modelName string, ts int64, input, output int64) (usage.Event, int64) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"request_id": requestID, "timestamp": strconv.FormatInt(ts, 10), "model": modelName,
			"api_key": key, "input_tokens": input, "output_tokens": output, "total_tokens": input + output,
		})
		if err != nil {
			t.Fatal(err)
		}
		ev, err := usage.NormalizeRaw(raw)
		if err != nil {
			t.Fatal(err)
		}
		if inserted, err := local.InsertEvents(t.Context(), []usage.Event{ev}); err != nil || inserted.Inserted != 1 {
			t.Fatalf("insert %s = %+v (%v)", requestID, inserted, err)
		}
		return ev, eventID(ev)
	}
	_, _ = insertRaw(oldSecret, "archived-old-owner", "gpt-4o", preArchiveMS, 100, 50)
	_, _ = insertRaw(survivor, "archived-survivor", "gpt-4o", preArchiveMS+50, 10, 5)
	archived, archivedID := insertRaw(oldSecret, "archived-before-adopt", "gpt-4o", archivedMS, 200, 100)
	archivedSurvivor, archivedSurvivorID := insertRaw(survivor, "archived-survivor-two", "gpt-4o", archivedMS+50, 20, 10)

	// A known model price makes both new statistics and estimated cost observable.
	// Price before archive metadata exists: deleting raw rows freezes price structure.
	if err := modelprice.New(db).ReplaceAll(t.Context(), map[string]model.ModelPrice{
		"gpt-4o": {Prompt: 2, Completion: 4, Cache: 1, CacheRead: 1, Source: "manual"},
	}); err != nil {
		t.Fatal(err)
	}
	projection := adaptersqliteidentityprojection.New(db)
	untilReady := func() {
		t.Helper()
		for i := 0; i < 200; i++ {
			res, err := projection.CatchUp(t.Context(), 1, time.Now().UnixMilli())
			if err != nil {
				t.Fatal(err)
			}
			if !res.Pending {
				return
			}
		}
		t.Fatal("canonical projection did not settle")
	}
	untilReady()

	// Archive metadata only: the existing retained raw rows and verified projections
	// stand in for an earlier archive's deleted raw rows.
	const runID, segmentDigest = "archived-adopt-run", "archived-adopt-segment"
	if _, err := db.Exec(`insert into usage_archive_runs(
		id,schema_version,format,status,cutoff_timestamp_ms,target_event_id,event_count,created_at_ms,updated_at_ms)
		values (?,1,'gzip-jsonl-v1','completed',?,?,2,?,?)`, runID, archivedMS+50, archivedID, archivedMS, archivedMS); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into usage_archive_segments(
		run_id,sequence,status,file_name,first_event_id,last_event_id,min_timestamp_ms,max_timestamp_ms,event_count,
		uncompressed_bytes,compressed_bytes,content_sha256,event_hash_digest,created_at_ms)
		values (?,1,'verified','segment.jsonl.gz',?,?,?,?,2,1,1,?,?,?)`,
		runID, archivedID, archivedSurvivorID, archived.TimestampMS, archivedSurvivor.TimestampMS,
		segmentDigest, segmentDigest, archivedMS); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []struct {
		event usage.Event
		id    int64
	}{{archived, archivedID}, {archivedSurvivor, archivedSurvivorID}} {
		if _, err := db.Exec(`insert into usage_archive_event_refs(
			event_hash,run_id,segment_sequence,raw_event_id,timestamp_ms,archived_at_ms,raw_deleted_at_ms)
			values (?,?,?,?,?,?,?)`, ev.event.EventHash, runID, 1, ev.id, ev.event.TimestampMS, archivedMS, archivedMS); err != nil {
			t.Fatal(err)
		}
		// Archive metadata contract: a deleted raw row is detached from its
		// ledger entry and its usage row is removed.
		if _, err := db.Exec(`update usage_event_identity_ledger set raw_event_id = null where event_hash = ?`, ev.event.EventHash); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`delete from usage_events where id = ?`, ev.id); err != nil {
			t.Fatal(err)
		}
	}

	// An existing other-key projection must remain untouched; the completed
	// checkpoint belongs to the binding revision before external adoption.
	var survivorBefore string
	if err := db.QueryRow(`select api_key_state || '/' || api_key_id from gateway_usage_identity_projection_v1
		where usage_event_id = ?`, archivedSurvivorID).Scan(&survivorBefore); err != nil {
		t.Fatal(err)
	}
	if survivorBefore != "mapped/"+survivorID {
		t.Fatalf("survivor projection = %q", survivorBefore)
	}

	call := func(method, resource, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, currentInstallManagementAPIV2Prefix+resource, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+strategyTestAdmin)
		rec := httptest.NewRecorder()
		app.canonicalAPI(rec, req)
		return rec
	}
	adopted := call(http.MethodPost, "api-keys/adopt-external", "{}")
	if adopted.Code != http.StatusOK {
		t.Fatalf("adopt = %d %s", adopted.Code, adopted.Body.String())
	}
	if puts.Load() != 0 {
		t.Fatalf("adopt wrote the user's CPA %d times", puts.Load())
	}
	var ids struct {
		Keys []struct {
			ID string `json:"id"`
		} `json:"keys"`
	}
	listed := call(http.MethodGet, "api-keys", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET api-keys = %d %s", listed.Code, listed.Body.String())
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &ids); err != nil {
		t.Fatal(err)
	}
	var newID string
	for _, key := range ids.Keys {
		if key.ID != survivorID {
			newID = key.ID
		}
	}
	if len(ids.Keys) != 2 || newID == "" {
		t.Fatalf("adopted IDs = %+v", ids.Keys)
	}

	// New backlog usage arrives after adoption and before the next worker poll.
	var adoptedStartMS int64
	if err := db.QueryRow(`select first_seen_at_ms from gateway_api_key_source_bindings
		where api_key_id = ? and retired_at_ms is null`, newID).Scan(&adoptedStartMS); err != nil {
		t.Fatal(err)
	}
	var boundHash string
	if err := db.QueryRow(`select api_key_hash from gateway_api_key_source_bindings
		where api_key_id = ? and retired_at_ms is null`, newID).Scan(&boundHash); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{oldSecret, newSecret} {
		if sha256Hex(secret) == boundHash {
			newSecret = secret
		}
	}
	if sha256Hex(newSecret) != boundHash {
		t.Fatalf("adopted binding hash = %s, want an adopted key", boundHash)
	}
	_, _ = insertRaw(newSecret, "post-adopt-backlog", "gpt-4o", adoptedStartMS, 40, 20)
	// Also insert a second retained event for survivor inside the queried window
	// so mid-recovery HTTP assertions genuinely prove non-zero retained rows are withheld.
	_, _ = insertRaw(survivor, "post-adopt-survivor", "gpt-4o", adoptedStartMS+500, 10, 5)
	var backlogID, survivorBacklogID int64
	if err := db.QueryRow(`select id from usage_events where request_id = ?`, "post-adopt-backlog").Scan(&backlogID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`select id from usage_events where request_id = ?`, "post-adopt-survivor").Scan(&survivorBacklogID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update usage_events set timestamp_ms = ? where id = ?`, adoptedStartMS, backlogID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`update usage_events set timestamp_ms = ? where id = ?`, adoptedStartMS+500, survivorBacklogID); err != nil {
		t.Fatal(err)
	}
	nowMS := adoptedStartMS + 2_000
	// Pin usage service clock and running collection phase deterministically.
	usageSvc := usageapp.New(usageadapter.New(db), func() usageapp.CollectionPhase { return usageapp.PhaseRunning })
	usageSvc.SetClock(func() int64 { return nowMS })
	app.usage = usageSvc
	// Cross-adoption window starts strictly before adoptedStartMS to verify partial/window_partial.
	window := "?from_ms=" + strconv.FormatInt(adoptedStartMS-1_000, 10) + "&to_ms=" + strconv.FormatInt(nowMS, 10)

	// Step bounded pages until replayRetained has written partial rows while
	// SQLite still holds the old binding_revision (status=backfilling).
	enteredBackfilling := false
	for i := range 30 {
		res, err := projection.CatchUp(t.Context(), 1, nowMS+int64(i))
		if err != nil {
			t.Fatal(err)
		}
		var status string
		var projRev, srcRev int64
		if err := db.QueryRow(`select p.status, p.binding_revision, s.revision
			from gateway_usage_identity_projection_state p
			join gateway_source_binding_revision s on s.id = 1
			where p.state_name = 'canonical_identity_v1'`).Scan(&status, &projRev, &srcRev); err != nil {
			t.Fatal(err)
		}
		if status == "backfilling" && res.Pending && projRev < srcRev {
			enteredBackfilling = true
			break
		}
	}
	if !enteredBackfilling {
		t.Fatal("did not observe mid-recovery backfilling state with stale binding_revision")
	}
	// Mid-recovery (partial replay written, old revision still held): HTTP must withhold all totals.
	midSummary := decodeUsage[usageapp.SummaryResponse](t, call(http.MethodGet, "api-keys/usage-summary"+window, ""))
	if midSummary.Coverage.State != "unknown" || midSummary.Coverage.Reason != "projection_catching_up" {
		t.Fatalf("mid-recovery summary coverage = %+v, want unknown/projection_catching_up", midSummary.Coverage)
	}
	for _, item := range midSummary.Items {
		if item.Calls != 0 || item.TotalTokens != 0 || item.LastUsedAtMS != nil {
			t.Fatalf("mid-recovery summary published numbers: %+v", item)
		}
	}
	midDetail := decodeUsage[usageapp.DetailResponse](t, call(http.MethodGet, "api-keys/"+newID+"/usage"+window, ""))
	if midDetail.Coverage.State != "unknown" || midDetail.Coverage.Reason != "projection_catching_up" || midDetail.Totals != nil {
		t.Fatalf("mid-recovery detail = %+v, want withheld unknown/projection_catching_up", midDetail)
	}

	untilReady()
	var survivorAfter, archivedOldState string
	if err := db.QueryRow(`select api_key_state || '/' || coalesce(api_key_id, '') from gateway_usage_identity_projection_v1
		where usage_event_id = ?`, archivedSurvivorID).Scan(&survivorAfter); err != nil {
		t.Fatal(err)
	}
	if survivorAfter != survivorBefore {
		t.Fatalf("survivor projection changed: %q -> %q", survivorBefore, survivorAfter)
	}
	if err := db.QueryRow(`select api_key_state from gateway_usage_identity_projection_v1
		where usage_event_id = ?`, archivedID).Scan(&archivedOldState); err != nil {
		t.Fatal(err)
	}
	if archivedOldState != "unknown" {
		t.Fatalf("archived projection before adoption = %q, want preserved unknown", archivedOldState)
	}

	summary := decodeUsage[usageapp.SummaryResponse](t, call(http.MethodGet, "api-keys/usage-summary"+window, ""))
	if summary.Coverage.State == "unknown" || summary.Coverage.Reason == "projection_catching_up" {
		t.Fatalf("post-recovery summary coverage = %+v", summary.Coverage)
	}
	var adoptedItem *usageapp.SummaryItem
	for i := range summary.Items {
		if summary.Items[i].KeyID == survivorID {
			continue
		}
		adoptedItem = &summary.Items[i]
	}
	if adoptedItem == nil || adoptedItem.KeyID != newID {
		t.Fatalf("adopted key summary missing: %+v", summary.Items)
	}
	if adoptedItem.Calls != 1 || adoptedItem.TotalTokens != 60 ||
		adoptedItem.EstimatedCostUSD == nil || *adoptedItem.EstimatedCostUSD <= 0 {
		t.Fatalf("adopted key summary = %+v, want backlog statistics and cost", adoptedItem)
	}
	detail := decodeUsage[usageapp.DetailResponse](t, call(http.MethodGet, "api-keys/"+newID+"/usage"+window, ""))
	if detail.Coverage.State != "partial" || detail.Coverage.Reason != "window_partial" {
		t.Fatalf("post-recovery cross-adoption detail coverage = %+v, want partial/window_partial", detail.Coverage)
	}
	if detail.Totals == nil || detail.Totals.Calls != 1 || detail.Totals.TotalTokens != 60 ||
		detail.Totals.EstimatedCostUSD == nil || *detail.Totals.EstimatedCostUSD <= 0 ||
		detail.Totals.LastUsedAtMS == nil || *detail.Totals.LastUsedAtMS != adoptedStartMS ||
		len(detail.Series) == 0 {
		t.Fatalf("adopted key detail = %+v", detail)
	}
	if body := call(http.MethodGet, "api-keys/"+newID+"/usage"+window, "").Body.String(); strings.Contains(body, oldSecret) || strings.Contains(body, newSecret) {
		t.Fatal("usage detail leaked a CPA key")
	}
}
