package freshadopt

// The tests here pin matchCredentialDocument's post-write contract and the
// executor's read-back decisions built on top of it. The rules under test:
//
//   - A pre-existing destination document must retain the source refresh secret.
//     A rotated refresh token is trusted only when this same run acknowledged a
//     put to a filename the destination reported absent AND the pinned provider
//     fields are bounded. Email, account keys, and unverified JWT claims can
//     only reject a candidate; they never prove rotation provenance.
//   - An unknown or lost upload reply is never resent. It settles only when the
//     destination read-back is byte-identical or keeps the refresh secret with
//     bounded provider fields; a rotated secret there is an unproven origin, so
//     the item fails and the live file is left alone.
//   - Any credential state or read-back error is failed/readback_failed and
//     uploads nothing.
//   - Refreshed evidence is offered to ObserveCredentials BEFORE the summary
//     checkpoint, so a crash can never leave durable success without it.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/freshstore"
)

// makeTestJWT builds a structurally valid, three-segment JWS whose signature is
// fake. It is deliberately NOT cryptographically verified anywhere in this
// package: parsing only reads the header shape (alg must be present and not
// "none") and the base64url payload claims. The signature exists so the document
// looks like the JWT CPA stores; it proves nothing about the issuer.
func makeTestJWT(claims map[string]any) string {
	headerBytes, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key"})
	payloadBytes, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("not-a-real-signature"))
}

// bareJWT concatenates raw, caller-supplied segments so a test can construct a
// malformed JWS (no signature, bad base64, "none" alg, no sub, opaque blob).
func bareJWT(segments ...string) string { return strings.Join(segments, ".") }

// jwtSegment base64url-encodes one header/payload object without padding.
func jwtSegment(t *testing.T, obj map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal jwt segment: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func runMigrationResult(t *testing.T, source, destination *fakeCPA, previous freshstore.AdoptionSummary, checkpoint Checkpoint) Result {
	t.Helper()
	sourceWire, err := NewSource(t.Context(), source.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	destinationWire, err := NewDestination(t.Context(), destination.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	result, err := New(sourceWire, destinationWire, migratingDecisions()).Run(context.Background(), previous, checkpoint)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	if err := freshstore.ValidateAdoptionSummary(result.Summary); err != nil {
		t.Fatalf("invalid adoption summary: %v", err)
	}
	return result
}

func mustJSONIndent(t *testing.T, obj map[string]any) []byte {
	t.Helper()
	encoded, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return append(encoded, '\n')
}

// destinationCredentialStateError wraps the real DestinationWire and reports an
// error for the named files' CredentialState calls while delegating every other
// call. It pins the pre-upload failure without re-implementing the client.
type destinationCredentialStateError struct {
	*DestinationWire
	fail      map[string]bool
	forcedErr error
}

func (d destinationCredentialStateError) CredentialState(ctx context.Context, name string) (CredentialState, error) {
	if d.fail[name] {
		return CredentialState{}, d.forcedErr
	}
	return d.DestinationWire.CredentialState(ctx, name)
}

// destinationDownloadError wraps the real DestinationWire and fails the named
// files' DownloadCredential calls, so a state/read pair can break exactly one
// half.
type destinationDownloadError struct {
	*DestinationWire
	fail      map[string]bool
	forcedErr error
}

func (d destinationDownloadError) DownloadCredential(ctx context.Context, name string) ([]byte, error) {
	if d.fail[name] {
		return nil, d.forcedErr
	}
	return d.DestinationWire.DownloadCredential(ctx, name)
}

// newWrappedDestination opens the real destination client over the fake.
func newWrappedDestination(t *testing.T, destination *fakeCPA) *DestinationWire {
	t.Helper()
	wire, err := NewDestination(t.Context(), destination.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// runWithDestination drives one executor run against an arbitrary Destination
// implementation (a wrapper over the real client), so a test can break exactly
// one read while the rest of the run talks to the fake.
func runWithDestination(t *testing.T, source *fakeCPA, destination Destination, previous freshstore.AdoptionSummary, checkpoint Checkpoint) Result {
	t.Helper()
	sourceWire, err := NewSource(t.Context(), source.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	result, err := New(sourceWire, destination, migratingDecisions()).Run(context.Background(), previous, checkpoint)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	if err := freshstore.ValidateAdoptionSummary(result.Summary); err != nil {
		t.Fatalf("invalid adoption summary: %v", err)
	}
	return result
}

// observationFor returns the refresh observation recorded for a credential file
// name, or nil when the run recorded none.
func observationFor(result Result, fileName string) *CredentialMigrationObservation {
	for index := range result.CredentialEvents {
		if result.CredentialEvents[index].Item == credentialItemName(fileName) {
			return &result.CredentialEvents[index]
		}
	}
	return nil
}

// [SAFE] A rotated refresh token found on read-back settles only when THIS run's
// upload was acknowledged to a name the destination reported absent. CPA v8's
// auto-refresh race rotates Kimi's refresh_token right after the upload; the
// bare Kimi file has no device_id, so the provider fields are its only bound.
func TestReadbackAcknowledgedUploadToAbsentNameAcceptsKimiRotationWithoutDeviceID(t *testing.T) {
	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("kimi-bare.json", "kimi",
		[]byte(`{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"kimi-at-1","refresh_token":"kimi-rt-1","expired":"2026-04-01T10:00:00Z"}`),
		false)

	destination := destinationFixture(t)
	// transformOnUpload simulates CPA auto-refreshing an OAuth credential before
	// read-back. Only the bounded provider fields and the tokens change; user
	// config (none here) is untouched.
	destination.transformOnUpload = func(_ string, raw []byte) []byte {
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("decode upload body: %v", err)
		}
		obj["access_token"] = "kimi-at-2-refreshed"
		obj["refresh_token"] = "kimi-rt-2-rotated"
		obj["expired"] = "2026-04-01T12:00:00Z"
		obj["last_refresh"] = "2026-04-01T11:00:00Z"
		return mustJSONIndent(t, obj)
	}

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
	item := itemByName(t, result.Summary, credentialItemName("kimi-bare.json"))
	if item.Outcome != freshstore.AdoptionMigrated || item.Reason != "" {
		t.Fatalf("acknowledged upload to an absent name must migrate the rotated Kimi token: outcome=%s reason=%q", item.Outcome, item.Reason)
	}
	if got := destination.uploadNames(); len(got) != 1 || got[0] != "kimi-bare.json" {
		t.Fatalf("want exactly one upload of kimi-bare.json, got %v", got)
	}
	obs := observationFor(result, "kimi-bare.json")
	if obs == nil {
		t.Fatal("a rotated token accepted by acknowledged upload must record a refresh observation")
	}
	if !obs.Refreshed || !obs.RefreshTokenRotated || obs.PreExisting {
		t.Fatalf("observation = %+v, want refreshed+rotated+not-preexisting", *obs)
	}
	stored, ok := destination.credential("kimi-bare.json")
	if !ok || !strings.Contains(string(stored), "kimi-rt-2-rotated") {
		t.Fatalf("destination must retain the rotated refresh token: %s", stored)
	}
	if result.OAuthRefreshedCount != 1 || result.OAuthRotatedCount != 1 {
		t.Fatalf("got refreshed=%d rotated=%d, want 1/1", result.OAuthRefreshedCount, result.OAuthRotatedCount)
	}
}

// [SAFE] The unknown-upload counter-case. When the upload's reply is lost there
// is no acknowledged provenance. If the read-back shows a rotated secret the
// item fails verify_mismatch, is never resent, and the live destination bytes are
// left exactly as the destination wrote them.
func TestReadbackLostUploadReplyRotatedSecretFailsWithoutResend(t *testing.T) {
	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("kimi-bare.json", "kimi",
		[]byte(`{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"kimi-at-1","refresh_token":"kimi-rt-1","expired":"2026-04-01T10:00:00Z"}`),
		false)
	// The source also holds a byte-identical Claude file. An exact read-back is
	// still success under a lost reply, so this control proves the assertion is
	// not lazily failing every unknown upload.
	claudeBody := `{"type":"claude","email":"carol@example.com","account_uuid":"uuid-carol","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`
	source.seedAuthFile("claude-exact.json", "claude", []byte(claudeBody), false)

	destination := destinationFixture(t)
	destination.lostUploadBody = true
	destination.transformOnUpload = func(name string, raw []byte) []byte {
		if name != "kimi-bare.json" {
			return raw
		}
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		obj["access_token"] = "kimi-at-2-refreshed"
		obj["refresh_token"] = "kimi-rt-2-rotated"
		obj["expired"] = "2026-04-01T12:00:00Z"
		obj["last_refresh"] = "2026-04-01T11:00:00Z"
		return mustJSONIndent(t, obj)
	}

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)

	rotated := itemByName(t, result.Summary, credentialItemName("kimi-bare.json"))
	if rotated.Outcome != freshstore.AdoptionFailed || rotated.Reason != "destination_refresh_token_diverged" {
		t.Fatalf("rotated secret behind a lost reply: got outcome=%s reason=%q, want failed/destination_refresh_token_diverged", rotated.Outcome, rotated.Reason)
	}
	if observationFor(result, "kimi-bare.json") != nil {
		t.Fatal("an unproven rotation must not record refresh evidence")
	}
	stored, ok := destination.credential("kimi-bare.json")
	if !ok || !strings.Contains(string(stored), "kimi-rt-2-rotated") {
		t.Fatalf("the live destination token must be preserved, not overwritten: %s", stored)
	}
	if counts := uploadCounts(destination.uploadNames()); counts["kimi-bare.json"] != 1 {
		t.Fatalf("an unknown upload must never be resent: %v", counts)
	}

	// Control: the lost reply to the identical Claude file settles by exact
	// read-back, proving the failure above is the rotated secret, not the lost
	// reply alone.
	exact := itemByName(t, result.Summary, credentialItemName("claude-exact.json"))
	if exact.Outcome != freshstore.AdoptionMigrated {
		t.Fatalf("identical bytes behind a lost reply: got outcome=%s reason=%q, want migrated", exact.Outcome, exact.Reason)
	}
	if counts := uploadCounts(destination.uploadNames()); counts["claude-exact.json"] != 1 {
		t.Fatalf("the exact file must be uploaded exactly once: %v", counts)
	}
	if result.OAuthRefreshedCount != 0 || result.OAuthRotatedCount != 0 {
		t.Fatalf("no refresh evidence may be recorded for either item: refreshed=%d rotated=%d", result.OAuthRefreshedCount, result.OAuthRotatedCount)
	}
}

// uploadCounts tallies the files the destination received.
func uploadCounts(names []string) map[string]int {
	counts := make(map[string]int, len(names))
	for _, name := range names {
		counts[name]++
	}
	return counts
}

// claudeSharedOrgSource is the Claude source fixture reused by the provenance
// tests. account_uuid and organization_uuid are complete on both sides, so only
// the refresh secret can decide trust.
const claudeSharedOrgSource = `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-shared","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`

// claudeSharedOrgRotated differs only in the rotated secret and advanced tokens.
const claudeSharedOrgRotated = `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-shared","access_token":"cl-at-2","refresh_token":"cl-rt-2-rotated","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`

// Pre-upload inspection has no acknowledged upload provenance. Matching account
// fields cannot authorize reuse of an already-rotated refresh secret.
func TestPreexistingRotatedRefreshTokenRequiresUploadProvenance(t *testing.T) {
	cases := []struct {
		name       string
		sourceJSON string
		destJSON   string
		wantKind   credentialMatchKind
	}{
		{
			name:       "claude same org/account, rotated secret",
			sourceJSON: claudeSharedOrgSource,
			destJSON:   claudeSharedOrgRotated,
			wantKind:   credentialMatchRefreshTokenDiverged,
		},
		{
			name:       "kimi bare rotated secret",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"k1","refresh_token":"k-rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"k2","refresh_token":"k-rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantKind:   credentialMatchRefreshTokenDiverged,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchCredentialDocument([]byte(tc.sourceJSON), []byte(tc.destJSON), false, false)
			if got.Kind != tc.wantKind {
				t.Fatalf("pre-existing rotation without upload provenance: kind=%v want %v", got.Kind, tc.wantKind)
			}
			if !got.RefreshTokenRotated {
				t.Fatalf("a diverged decision must report RefreshTokenRotated=true: %+v", got)
			}
		})
	}
}

// [SAFE] A rotated secret is only ever trusted under acknowledged provenance; the
// same bytes without that flag are a divergence. Both halves are asserted so the
// gate itself, not a coincidence, decides the result.
func TestAcknowledgedUploadIsTheOnlyRotationProvenance(t *testing.T) {
	withProvenance := matchCredentialDocument([]byte(claudeSharedOrgSource), []byte(claudeSharedOrgRotated), false, true)
	if withProvenance.Kind != credentialMatchRefreshed || !withProvenance.RefreshTokenRotated || withProvenance.Provider != "claude" {
		t.Fatalf("acknowledged bounded rotation must match refreshed: %+v", withProvenance)
	}
	withoutProvenance := matchCredentialDocument([]byte(claudeSharedOrgSource), []byte(claudeSharedOrgRotated), false, false)
	if withoutProvenance.Kind != credentialMatchRefreshTokenDiverged {
		t.Fatalf("the identical bytes without provenance must diverge: %+v", withoutProvenance)
	}
}

// [SAFE] An unchanged refresh secret is NOT rotation: it settles by byte equality
// or, when the provider refreshed access_token/expiry, by bounded-field
// continuity only if every user config field is untouched.
func TestUnchangedSecretContinuityAndBoundedFields(t *testing.T) {
	src := `{"type":"kimi","domain":"kimi.com","device_id":"dev-k","access_token":"at-1","refresh_token":"rt-stable","expired":"2026-04-01T10:00:00Z","proxy_url":"http://127.0.0.1:7890","custom_note":"keep-me"}`
	refreshed := `{"type":"kimi","domain":"kimi.com","device_id":"dev-k","access_token":"at-2","refresh_token":"rt-stable","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:7890","custom_note":"keep-me"}`

	got := matchCredentialDocument([]byte(src), []byte(refreshed), false, false)
	if got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated {
		t.Fatalf("unchanged secret with bounded refresh must be refreshed, not rotated: %+v", got)
	}

	t.Run("byte identical is exact", func(t *testing.T) {
		exact := matchCredentialDocument([]byte(src), []byte(src), false, false)
		if exact.Kind != credentialMatchExact || exact.RefreshTokenRotated {
			t.Fatalf("identical bytes must be exact: %+v", exact)
		}
	})

	for _, tc := range []struct {
		name, mutated string
		want          credentialMatchKind
	}{
		{"proxy_url changed", `{"type":"kimi","domain":"kimi.com","device_id":"dev-k","access_token":"at-2","refresh_token":"rt-stable","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:9999","custom_note":"keep-me"}`, credentialMatchMismatch},
		{"unknown field changed", `{"type":"kimi","domain":"kimi.com","device_id":"dev-k","access_token":"at-2","refresh_token":"rt-stable","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:7890","custom_note":"edited"}`, credentialMatchMismatch},
		{"unknown field dropped", `{"type":"kimi","domain":"kimi.com","device_id":"dev-k","access_token":"at-2","refresh_token":"rt-stable","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:7890"}`, credentialMatchMismatch},
		{"device_id changed", `{"type":"kimi","domain":"kimi.com","device_id":"dev-other","access_token":"at-2","refresh_token":"rt-stable","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:7890","custom_note":"keep-me"}`, credentialMatchIdentityConflict},
	} {
		t.Run(tc.name+" is not a bounded refresh", func(t *testing.T) {
			if got := matchCredentialDocument([]byte(src), []byte(tc.mutated), false, false); got.Kind != tc.want {
				t.Fatalf("%s: got %+v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// [SAFE] Static (non-OAuth) credentials have no refresh contract: an access token
// change can never match, whether or not an upload was acknowledged.
func TestStaticCredentialAccessTokenChangeNeverMatches(t *testing.T) {
	src := `{"type":"gemini","email":"svc@example.com","access_token":"static-at-1"}`
	dst := `{"type":"gemini","email":"svc@example.com","access_token":"static-at-2"}`
	for _, ack := range []bool{false, true} {
		if got := matchCredentialDocument([]byte(src), []byte(dst), false, ack); got.Kind != credentialMatchMismatch {
			t.Fatalf("acknowledgedUpload=%v: a static token change must mismatch, got %+v", ack, got)
		}
	}
}

// [SAFE] Malformed or unverifiable id_tokens must never act as an identity
// anchor. Each malformed token is paired with a source file that has NO email,
// account_id, or sub, and a destination that backfills account_id="acct-x". Only
// a parseable JWT whose nested chatgpt_account_id equals "acct-x" would let that
// backfill through (see TestCodexBackfillAccountIDRequiresMatchingJWTClaim).
// Because each malformed token parses to no claims here, the backfill fails and
// the mutation is a mismatch. The forward assertion pins that a malformed token
// yields no claims at all.
func TestMalformedJWTNeverBackfillsIdentityAnchor(t *testing.T) {
	goodHeaderWithClaims := makeTestJWT(map[string]any{
		"sub":   "auth0|alice",
		"email": "alice@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-x",
		},
	})
	cases := []struct {
		name    string
		idToken string
	}{
		{
			name:    "no signature segment",
			idToken: bareJWT(jwtSegment(t, map[string]any{"alg": "RS256"}), jwtSegment(t, map[string]any{"sub": "auth0|alice"})),
		},
		{
			name:    "empty signature segment",
			idToken: bareJWT(jwtSegment(t, map[string]any{"alg": "RS256"}), jwtSegment(t, map[string]any{"sub": "auth0|alice"}), ""),
		},
		{
			name:    "invalid base64 signature",
			idToken: bareJWT(jwtSegment(t, map[string]any{"alg": "RS256"}), jwtSegment(t, map[string]any{"sub": "auth0|alice"}), "!!"),
		},
		{
			name:    "none algorithm",
			idToken: bareJWT(jwtSegment(t, map[string]any{"alg": "none"}), jwtSegment(t, map[string]any{"sub": "auth0|alice"}), "c2ln"),
		},
		{
			name:    "missing subject claim",
			idToken: bareJWT(jwtSegment(t, map[string]any{"alg": "RS256"}), jwtSegment(t, map[string]any{"email": "alice@example.com"}), "c2ln"),
		},
		{
			name:    "opaque token",
			idToken: "not-a-jwt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if claims := parseJWTIdentityClaims(tc.idToken); claims.Valid {
				t.Fatalf("%s parsed as a valid identity: %+v", tc.name, claims)
			}

			src := `{"type":"codex","id_token":"` + tc.idToken + `","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`
			dst := `{"type":"codex","id_token":"` + tc.idToken + `","account_id":"acct-x","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
			if got := matchCredentialDocument([]byte(src), []byte(dst), false, false); got.Kind != credentialMatchMismatch {
				t.Fatalf("%s: a malformed token backed an identity anchor, got %+v", tc.name, got)
			}
		})
	}

	// Control: the SAME backfill shape with a well-formed token that carries the
	// claim does match, so the cases above fail on token parsing, not on shape.
	src := `{"type":"codex","id_token":"` + goodHeaderWithClaims + `","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`
	dst := `{"type":"codex","id_token":"` + goodHeaderWithClaims + `","account_id":"acct-x","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
	if got := matchCredentialDocument([]byte(src), []byte(dst), false, false); got.Kind != credentialMatchRefreshed {
		t.Fatalf("control: a well-formed matching token must allow the backfill, got %+v", got)
	}

	// XAI: a refreshed id_token must carry a sub that matches the source's. An
	// opaque destination token parses to no claims, so the bounded refresh fails
	// and the rotated secret diverges.
	xaiSrc := `{"type":"xai","id_token":"` + makeTestJWT(map[string]any{"sub": "xai-alice", "email": "alice@x.ai"}) + `","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"expired":"2026-04-01T10:00:00Z"}`
	xaiDst := `{"type":"xai","id_token":"opaque-non-jwt","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-2","token_type":"Bearer","expires_in":3600,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
	if got := matchCredentialDocument([]byte(xaiSrc), []byte(xaiDst), false, true); got.Kind != credentialMatchRefreshTokenDiverged {
		t.Fatalf("xai opaque id_token must not anchor a rotated secret, got %+v", got)
	}
}

// [SAFE] Post-upload bare Kimi with a VALID provider shape must migrate even when
// the destination rotated its refresh token, because this run's upload was
// acknowledged to a name the destination reported absent. The rotated secret is
// trusted through the post-upload path, not through any account claim.
func TestPostUploadBareKimiRotatedSecretMigratesWhenAcknowledged(t *testing.T) {
	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	// No device_id: a bare Kimi file. Its only bounds are domain/base_url.
	source.seedAuthFile("kimi-bare.json", "kimi",
		[]byte(`{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"kimi-at-1","refresh_token":"kimi-rt-1","expired":"2026-04-01T10:00:00Z"}`),
		false)

	destination := destinationFixture(t)
	destination.transformOnUpload = func(_ string, raw []byte) []byte {
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		obj["access_token"] = "kimi-at-2"
		obj["refresh_token"] = "kimi-rt-2"
		obj["expired"] = "2026-04-01T12:00:00Z"
		obj["last_refresh"] = "2026-04-01T11:00:00Z"
		return mustJSONIndent(t, obj)
	}

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
	item := itemByName(t, result.Summary, credentialItemName("kimi-bare.json"))
	if item.Outcome != freshstore.AdoptionMigrated {
		t.Fatalf("post-upload acknowledged bare Kimi rotation: got outcome=%s reason=%q, want migrated", item.Outcome, item.Reason)
	}
	obs := observationFor(result, "kimi-bare.json")
	if obs == nil || !obs.Refreshed || !obs.RefreshTokenRotated || obs.PreExisting || obs.Provider != "kimi" {
		t.Fatalf("observation = %+v, want refreshed+rotated+not-preexisting+provider kimi", obs)
	}
}

// [SAFE] A CredentialState error is a failed/readback_failed item and uploads
// nothing. Both the pre-existing read and the download that follows it are
// broken on the same file so exactly one half (state vs download) can be wrong at
// a time. A clean companion file proves the failure is the broken read, not the
// run.
func TestPreflightCredentialStateOrDownloadErrorFailsWithoutUpload(t *testing.T) {
	body := []byte(`{"type":"claude","email":"dana@example.com","account_uuid":"uuid-dana","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`)

	t.Run("state error on a pre-existing file", func(t *testing.T) {
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("claude-pre.json", "claude", body, false)
		source.seedAuthFile("claude-clean.json", "claude",
			[]byte(`{"type":"claude","email":"erin@example.com","account_uuid":"uuid-erin","access_token":"at-c","refresh_token":"rt-c","expired":"2026-04-01T10:00:00Z"}`), false)

		destination := destinationFixture(t)
		destination.seedAuthFile("claude-pre.json", "claude", []byte(`{"type":"claude","email":"dana@example.com","account_uuid":"uuid-dana","access_token":"at-old","refresh_token":"rt-old","expired":"2026-04-01T09:00:00Z"}`), false)
		wrapper := destinationCredentialStateError{
			DestinationWire: newWrappedDestination(t, destination),
			fail:            map[string]bool{"claude-pre.json": true},
			forcedErr:       errors.New("credential lookup refused"),
		}

		result := runWithDestination(t, source, wrapper, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("claude-pre.json"))
		if item.Outcome != freshstore.AdoptionFailed || item.Reason != "readback_failed" {
			t.Fatalf("state error must be failed/readback_failed: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
		if item.SourceSHA256 != digestSHA256(body) {
			t.Fatalf("the recorded digest must be the source bytes this run read: %s", item.SourceSHA256)
		}
		if counts := uploadCounts(destination.uploadNames()); counts["claude-pre.json"] != 0 {
			t.Fatalf("a state error must upload nothing, got %v", counts)
		}
		got, ok := destination.credential("claude-pre.json")
		if !ok || strings.Contains(string(got), "at-1") {
			t.Fatalf("the destination file must be untouched: %s", got)
		}
		// readback_failed is not a pre-write retry reason: the summary settles it.
		if result.Summary.Retryable(item.Item) {
			t.Fatal("readback_failed must not be treated as retryable")
		}

		clean := itemByName(t, result.Summary, credentialItemName("claude-clean.json"))
		if clean.Outcome != freshstore.AdoptionMigrated {
			t.Fatalf("the clean companion must still migrate: outcome=%s reason=%q", clean.Outcome, clean.Reason)
		}
	})

	t.Run("download error on a pre-existing file", func(t *testing.T) {
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("claude-pre.json", "claude", body, false)

		destination := destinationFixture(t)
		destination.seedAuthFile("claude-pre.json", "claude", body, false)
		wrapper := destinationDownloadError{
			DestinationWire: newWrappedDestination(t, destination),
			fail:            map[string]bool{"claude-pre.json": true},
			forcedErr:       errors.New("credential read refused"),
		}

		result := runWithDestination(t, source, wrapper, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("claude-pre.json"))
		if item.Outcome != freshstore.AdoptionFailed || item.Reason != "readback_failed" {
			t.Fatalf("download error must be failed/readback_failed: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
		if counts := uploadCounts(destination.uploadNames()); counts["claude-pre.json"] != 0 {
			t.Fatalf("a download error must upload nothing, got %v", counts)
		}
	})
}

// [SAFE] A read error AFTER the upload measured the change is readback_failed and
// is not resent. The fake's failDownload makes the post-upload DownloadCredential
// fail while the state read (which lists the file) succeeds, so the executor hits
// stateErr==nil but readErr!=nil.
func TestPostUploadReadErrorIsReadbackFailedAndNotResent(t *testing.T) {
	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("claude-post.json", "claude",
		[]byte(`{"type":"claude","email":"frank@example.com","account_uuid":"uuid-frank","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`), false)

	destination := destinationFixture(t)
	destination.failDownload = map[string]bool{"claude-post.json": true}

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
	item := itemByName(t, result.Summary, credentialItemName("claude-post.json"))
	if item.Outcome != freshstore.AdoptionFailed || item.Reason != "readback_failed" {
		t.Fatalf("post-upload read error must be failed/readback_failed: outcome=%s reason=%q", item.Outcome, item.Reason)
	}
	if counts := uploadCounts(destination.uploadNames()); counts["claude-post.json"] != 1 {
		t.Fatalf("the upload happened exactly once and must not be resent: %v", counts)
	}
	if item.SourceSHA256 != digestSHA256([]byte(`{"type":"claude","email":"frank@example.com","account_uuid":"uuid-frank","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`)) {
		t.Fatalf("the recorded digest must be the source bytes: %s", item.SourceSHA256)
	}
}

// [SAFE] Refreshed evidence must reach ObserveCredentials BEFORE the durable item
// checkpoint. The checkpoint that persists the item asserts the receipt arrived
// first; a crash between them could otherwise leave a durable success with no
// rotation record.
func TestObserveCredentialsPrecedesItemCheckpoint(t *testing.T) {
	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("claude-observe.json", "claude",
		[]byte(`{"type":"claude","email":"gina@example.com","account_uuid":"uuid-gina","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`), false)

	destination := destinationFixture(t)
	destination.transformOnUpload = func(_ string, raw []byte) []byte {
		var obj map[string]any
		_ = json.Unmarshal(raw, &obj)
		obj["access_token"] = "at-2"
		obj["refresh_token"] = "rt-2"
		obj["expired"] = "2026-04-01T12:00:00Z"
		obj["last_refresh"] = "2026-04-01T11:00:00Z"
		return mustJSONIndent(t, obj)
	}

	var observed []CredentialMigrationObservation
	var observedSeq int
	checkpointArg := -1
	item := credentialItemName("claude-observe.json")

	sourceWire, err := NewSource(t.Context(), source.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	destinationWire, err := NewDestination(t.Context(), destination.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	executor := New(sourceWire, destinationWire, migratingDecisions())
	executor.ObserveCredentials(func(obs CredentialMigrationObservation) {
		observedSeq++
		observed = append(observed, obs)
	})
	sawItem := false
	_, err = executor.Run(context.Background(), freshstore.AdoptionSummary{}, func(current freshstore.AdoptionSummary) error {
		if current.Index(item) >= 0 {
			sawItem = true
			checkpointArg = observedSeq
		}
		return nil
	})
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}

	if !sawItem {
		t.Fatalf("the run never checkpointed %s", item)
	}
	if len(observed) != 1 || observed[0].Item != item {
		t.Fatalf("want exactly one observation for %s, got %+v", item, observed)
	}
	if !observed[0].Refreshed || !observed[0].RefreshTokenRotated {
		t.Fatalf("observation must carry refreshed+rotated evidence: %+v", observed[0])
	}
	if checkpointArg != 1 {
		t.Fatalf("the durable checkpoint for %s must observe the receipt first, saw %d observation(s)", item, checkpointArg)
	}
}

// [SAFE] Security boundaries: every unauthorized mutation — identity conflict,
// refresh-token divergence, config drift, timestamp downgrade, blanked token,
// static/unknown provider change, corrupt or nested mismatch — must fail closed.
// Pre-existing files are judged WITHOUT upload provenance, so a rotated secret is
// a divergence; a same-secret-but-drifted field is a mismatch.
func TestOAuthSecurityBoundariesFailClosed(t *testing.T) {
	codexJWTAlice := makeTestJWT(map[string]any{
		"sub":   "auth0|alice",
		"email": "alice@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-alice",
			"chatgpt_plan_type":  "plus",
		},
	})
	codexJWTBobSub := makeTestJWT(map[string]any{
		"sub":   "auth0|bob",
		"email": "alice@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-alice",
			"chatgpt_plan_type":  "plus",
		},
	})
	codexJWTBobAcct := makeTestJWT(map[string]any{
		"sub":   "auth0|alice",
		"email": "alice@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-bob",
			"chatgpt_plan_type":  "plus",
		},
	})
	xaiJWTAlice := makeTestJWT(map[string]any{"sub": "xai-alice", "email": "alice@x.ai"})
	xaiJWTBob := makeTestJWT(map[string]any{"sub": "xai-bob", "email": "alice@x.ai"})
	agSrcBinding := expectedAntigravityGrantBinding("rt-1", "at-1")
	agDstBinding := expectedAntigravityGrantBinding("rt-1", "at-2")
	type secCase struct {
		name       string
		sourceType string
		sourceJSON string
		destJSON   string
		wantMatch  credentialMatchKind
		wantReason string
	}
	cases := []secCase{
		{
			name:       "provider type changed codex to claude",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "provider type changed kimi to kimi-ai",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi-ai","domain":"kimi.ai","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different email",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","project_id":"p1","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"bob@example.com","project_id":"p1","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different codex account_id",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","account_id":"acct-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"codex","email":"alice@example.com","account_id":"acct-2","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different codex JWT sub",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","id_token":"` + codexJWTAlice + `","account_id":"acct-alice","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"codex","id_token":"` + codexJWTBobSub + `","account_id":"acct-alice","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different codex JWT chatgpt_account_id",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","id_token":"` + codexJWTAlice + `","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"codex","id_token":"` + codexJWTBobAcct + `","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different claude account_uuid",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","organization_uuid":"org-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-2","organization_uuid":"org-1","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different claude organization_uuid",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","organization_uuid":"org-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","organization_uuid":"org-2","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different kimi device_id",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.com","device_id":"dev-2","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different kimi domain",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.ai","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different antigravity project_id",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","project_id":"proj-2","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "same filename different xai sub and JWT sub",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","id_token":"` + xaiJWTAlice + `","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","id_token":"` + xaiJWTBob + `","sub":"xai-bob","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "user config proxy_url modified during refresh",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","proxy_url":"http://127.0.0.1:7890"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:9999"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "user config priority modified during refresh",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","priority":10}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","priority":99}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "disabled flag flipped true during refresh of enabled credential",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","disabled":true}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "access_token blanked to empty string",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "refresh_token blanked to empty string",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "whitespace-only access_token rejected",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","device_id":"dev-1","access_token":"   ","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "corrupted JSON destination",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{not-valid-json`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "unknown field added on destination during refresh",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","unexpected_extra":"value"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "unknown field dropped on destination during refresh",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","custom_note":"keep-me"}`,
			destJSON:   `{"type":"kimi","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "unknown field modified on destination during refresh",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","custom_meta":{"tier":"pro"}}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","custom_meta":{"tier":"free"}}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "nested unknown object added on destination",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","metadata":{"tier":"pro"}}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","metadata":{"tier":"pro","nested":{"evil":true}}}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "backward expired timestamp rejected even with forward last_refresh",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T11:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "backward antigravity timestamp rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T12:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "malformed expired timestamp rejected",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-1","expired":"not-rfc3339","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "non-positive expires_in rejected on antigravity",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":0,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "access_token mutated without timestamp advancement rejected",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "unanchored bare token rotation is a divergence",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchRefreshTokenDiverged, wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "kimi without device_id rotating refresh_token is a divergence",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","access_token":"at-2","refresh_token":"rt-2","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchRefreshTokenDiverged, wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "codex backfill account_id without matching JWT claim rejected",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"codex","email":"alice@example.com","account_id":"unverified-acct","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "codex malformed non-JWT id_token rejected",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"codex","email":"alice@example.com","id_token":"not-a-jwt","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "auth_kind apikey token mutation rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","auth_kind":"apikey","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","auth_kind":"apikey","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "non-OAuth vertex token mutation rejected",
			sourceType: "vertex",
			sourceJSON: `{"type":"vertex","email":"sa@proj.iam","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"vertex","email":"sa@proj.iam","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "non-OAuth meta token mutation rejected",
			sourceType: "meta",
			sourceJSON: `{"type":"meta","email":"alice@meta.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"meta","email":"alice@meta.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "non-OAuth devin token mutation rejected",
			sourceType: "devin",
			sourceJSON: `{"type":"devin","email":"alice@devin.ai","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"devin","email":"alice@devin.ai","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "non-OAuth gemini token mutation rejected",
			sourceType: "gemini",
			sourceJSON: `{"type":"gemini","email":"alice@gmail.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"gemini","email":"alice@gmail.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "unknown plugin provider token mutation rejected",
			sourceType: "custom-plugin",
			sourceJSON: `{"type":"custom-plugin","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"custom-plugin","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "OAuth provider with empty source refresh_token stays strict",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-1","refresh_token":"","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-new","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "kimi default domain mismatch for kimi type rejected",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","device_id":"dev-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"kimi","domain":"kimi.ai","base_url":"https://api.kimi.ai/coding","device_id":"dev-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity invalid non-RFC3339 last_refresh rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"not-rfc3339"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity regressing last_refresh rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T11:30:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity dropped last_refresh rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity mismatched cpa_signature_cache_grant_binding hash rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + agSrcBinding + `","cpa_signature_cache_grant_binding":"grant:0000000000000000"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity altered cpa_signature_cache_grant rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:other99998888777","cpa_signature_cache_grant_binding":"` + agDstBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity retained grant rejected when source binding was stale",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:stale00001111222","cpa_signature_cache_grant_binding":"grant:wrong00001111222"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:stale00001111222","cpa_signature_cache_grant_binding":"` + agDstBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity dropped cpa_signature_cache_grant_binding rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity non-string cpa_signature_cache_grant rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":123,"cpa_signature_cache_grant_binding":"` + agDstBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity whitespace cpa_signature_cache_grant_binding rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + agSrcBinding + `","cpa_signature_cache_grant_binding":"   "}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity non-string paid_tier rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","paid_tier":123}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity empty paid_tier rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","paid_tier":"g1-pro-tier"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","paid_tier":""}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "claude non-string organization_type rejected",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","organization_type":true}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "claude whitespace rate_limit_tier rejected",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","access_token":"at-1","refresh_token":"rt-1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-1","access_token":"at-2","refresh_token":"rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","rate_limit_tier":"   "}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai token_endpoint redirected to another host rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://other.example/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchIdentityConflict, wantReason: "identity_conflict",
		},
		{
			name:       "xai token_endpoint added when absent in source rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai token_endpoint dropped when present in source rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai non-https token_endpoint rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"http://auth.x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"http://auth.x.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity last_refresh-only addition with frozen timestamp and expired rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"1970-01-01T00:00:01Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity last_refresh-only bump with frozen timestamp and expired rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:30:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity partial cpa_signature_cache_grant introduced without binding rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + agSrcBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity partial cpa_signature_cache_grant_binding introduced without grant rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant_binding":"` + agDstBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding added on re-bind when absent in source rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + agSrcBinding + `","cpa_signature_cache_grant_binding":"` + agDstBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding added without re-bind when absent in source rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding retained on valid re-bind rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agDstBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding mutated on valid re-bind rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agDstBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:9999888877776666"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding mutated without grant re-bind rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:9999888877776666"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding cleared without grant re-bind rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + agSrcBinding + `"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity cpa_signature_cache_grant_home_binding cleared when grant and binding absent rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "antigravity paid_tier changed from empty string to whitespace rejected",
			sourceType: "antigravity",
			sourceJSON: `{"type":"antigravity","email":"alice@example.com","access_token":"at-1","refresh_token":"rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","paid_tier":""}`,
			destJSON:   `{"type":"antigravity","email":"alice@example.com","access_token":"at-2","refresh_token":"rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","paid_tier":"   "}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai identical non-x.ai https token_endpoint rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://other.example/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://other.example/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai lookalike non-x.ai host token_endpoint rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://otherx.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://otherx.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai token_endpoint with userinfo rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://user:pass@auth.x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://user:pass@auth.x.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai token_endpoint with query rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token?x=1","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token?x=1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai token_endpoint with fragment rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token#frag","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token#frag","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
		{
			name:       "xai relative token_endpoint rejected",
			sourceType: "xai",
			sourceJSON: `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-1","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"/oauth/token","expired":"2026-04-01T10:00:00Z"}`,
			destJSON:   `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"at-2","refresh_token":"rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantMatch:  credentialMatchMismatch, wantReason: "verify_mismatch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMatch := matchCredentialDocument([]byte(tc.sourceJSON), []byte(tc.destJSON), false, false)
			if gotMatch.Kind != tc.wantMatch {
				t.Fatalf("matchCredentialDocument kind = %v, want %v", gotMatch.Kind, tc.wantMatch)
			}

			// Consumer-visible: the destination holds these differing bytes under
			// the same name before the run, so the executor must fail without
			// uploading and leave the file alone.
			source := newFakeCPA(t, "src-key")
			source.config = map[string]any{"config-version": 8}
			source.seedAuthFile("cred.json", tc.sourceType, []byte(tc.sourceJSON), false)

			destination := destinationFixture(t)
			destination.seedAuthFile("cred.json", tc.sourceType, []byte(tc.destJSON), false)

			result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
			item := itemByName(t, result.Summary, credentialItemName("cred.json"))
			if item.Outcome != freshstore.AdoptionFailed || item.Reason != tc.wantReason {
				t.Fatalf("pre-existing %q: got outcome=%s reason=%q, want failed/%s", tc.name, item.Outcome, item.Reason, tc.wantReason)
			}
			if counts := uploadCounts(destination.uploadNames()); counts["cred.json"] != 0 {
				t.Fatalf("a pre-existing unresolved file must not be uploaded: %v", counts)
			}
			got, ok := destination.credential("cred.json")
			if !ok || string(got) != tc.destJSON {
				t.Fatalf("destination bytes were modified!\ngot:  %s\nwant: %s", string(got), tc.destJSON)
			}
		})
	}
}

// [SAFE] Pre-existing destination files with a conflicting identity or a
// diverged refresh token fail closed WITHOUT uploading and WITHOUT overwriting.
// The Claude case shares organization_uuid, so it pins the rule that a shared
// account/org anchor alone never licenses trusting the rotated secret.
func TestOAuthPreUploadRefusesIdentityConflictAndDivergedRefreshTokenWithoutOverwrite(t *testing.T) {
	cases := []struct {
		name       string
		fileName   string
		sourceType string
		sourceJSON string
		destType   string
		destJSON   string
		destDis    bool
		wantReason string
	}{
		{
			name:       "pre-upload same provider different email account",
			fileName:   "claude-shared.json",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","access_token":"at-a","refresh_token":"rt-a","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "claude",
			destJSON:   `{"type":"claude","email":"bob@example.com","account_uuid":"uuid-bob","access_token":"at-b","refresh_token":"rt-b","expired":"2026-04-01T12:00:00Z"}`,
			wantReason: "identity_conflict",
		},
		{
			name:       "pre-upload same account same org but rotated secret is refused",
			fileName:   "claude-org.json",
			sourceType: "claude",
			sourceJSON: claudeSharedOrgSource,
			destType:   "claude",
			destJSON:   claudeSharedOrgRotated,
			wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "pre-upload different provider type",
			fileName:   "shared.json",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-cx","refresh_token":"rt-cx","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "claude",
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-cl","refresh_token":"rt-cl","expired":"2026-04-01T12:00:00Z"}`,
			wantReason: "identity_conflict",
		},
		{
			name:       "pre-upload different account even when destination disabled differs",
			fileName:   "disabled-conflict.json",
			sourceType: "codex",
			sourceJSON: `{"type":"codex","email":"alice@example.com","access_token":"at-a","refresh_token":"rt-a","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "codex",
			destJSON:   `{"type":"codex","email":"bob@example.com","access_token":"at-b","refresh_token":"rt-b","expired":"2026-04-01T12:00:00Z","disabled":true}`,
			destDis:    true,
			wantReason: "identity_conflict",
		},
		{
			name:       "pre-upload diverged refresh_token with modified user config",
			fileName:   "kimi-diverged.json",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-old","refresh_token":"rt-stale","expired":"2026-04-01T10:00:00Z","proxy_url":"http://127.0.0.1:7890"}`,
			destType:   "kimi",
			destJSON:   `{"type":"kimi","domain":"kimi.com","device_id":"dev-1","access_token":"at-live","refresh_token":"rt-live-rotated","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","proxy_url":"http://127.0.0.1:8888"}`,
			wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "pre-upload diverged refresh_token on unanchored bare credential",
			fileName:   "kimi-bare-diverged.json",
			sourceType: "kimi",
			sourceJSON: `{"type":"kimi","domain":"kimi.com","access_token":"at-old","refresh_token":"rt-stale","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "kimi",
			destJSON:   `{"type":"kimi","domain":"kimi.com","access_token":"at-live","refresh_token":"rt-live-rotated","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "pre-upload diverged refresh_token when destination was disabled by operator",
			fileName:   "claude-disabled-diverged.json",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-old","refresh_token":"rt-stale","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "claude",
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-live","refresh_token":"rt-live-rotated","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","disabled":true}`,
			destDis:    true,
			wantReason: "destination_refresh_token_diverged",
		},
		{
			name:       "pre-upload diverged refresh_token when destination stays enabled",
			fileName:   "claude-source-disabled.json",
			sourceType: "claude",
			sourceJSON: `{"type":"claude","email":"alice@example.com","access_token":"at-old","refresh_token":"rt-stale","expired":"2026-04-01T10:00:00Z"}`,
			destType:   "claude",
			destJSON:   `{"type":"claude","email":"alice@example.com","access_token":"at-live","refresh_token":"rt-live-rotated","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`,
			wantReason: "destination_refresh_token_diverged",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := newFakeCPA(t, "src-key")
			source.config = map[string]any{"config-version": 8}
			source.seedAuthFile(tc.fileName, tc.sourceType, []byte(tc.sourceJSON), false)

			destination := destinationFixture(t)
			destination.seedAuthFile(tc.fileName, tc.destType, []byte(tc.destJSON), tc.destDis)

			result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
			item := itemByName(t, result.Summary, credentialItemName(tc.fileName))
			if item.Outcome != freshstore.AdoptionFailed || item.Reason != tc.wantReason {
				t.Fatalf("%s: got outcome=%s reason=%q, want failed/%s", tc.name, item.Outcome, item.Reason, tc.wantReason)
			}
			if len(destination.uploadNames()) != 0 {
				t.Fatalf("%s: pre-upload conflict must NOT upload, got uploads=%v", tc.name, destination.uploadNames())
			}
			gotBytes, ok := destination.credential(tc.fileName)
			if !ok || string(gotBytes) != tc.destJSON {
				t.Fatalf("%s: destination bytes were modified!\ngot:  %s\nwant: %s", tc.name, string(gotBytes), tc.destJSON)
			}
			if result.OAuthRefreshedCount != 0 || result.OAuthRotatedCount != 0 {
				t.Fatalf("%s: a refused pre-existing file must not record refresh evidence", tc.name)
			}
		})
	}
}

// [SAFE] Idempotency and Beta.1 recovery:
//  1. A crash before the durable checkpoint leaves the rotated bytes on the
//     destination but no record. The replay must recognise them as PRE-EXISTING
//     (no acknowledged upload) and therefore refuse to trust the rotation: the
//     item fails destination_refresh_token_diverged and is never re-uploaded.
//  2. A partial retry uploads only the remaining retryable item and records
//     refreshing evidence for exactly the items it uploaded this run.
func TestOAuthIdempotencyCrashBeforeCheckpointAndPartialRetry(t *testing.T) {
	t.Run("crash before checkpoint replays without trusting or re-uploading the rotation", func(t *testing.T) {
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("01-kimi.json", "kimi", []byte(`{"type":"kimi","domain":"kimi.com","base_url":"https://api.kimi.com/coding","device_id":"dev-crash-1","access_token":"km-at-1","refresh_token":"km-rt-1","expired":"2026-04-01T10:00:00Z"}`), false)
		source.seedAuthFile("02-claude.json", "claude", []byte(`{"type":"claude","email":"bob@example.com","account_uuid":"acct-bob","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`), false)

		destination := destinationFixture(t)
		destination.transformOnUpload = func(name string, raw []byte) []byte {
			var obj map[string]any
			_ = json.Unmarshal(raw, &obj)
			obj["access_token"] = "refreshed-at-" + name
			obj["refresh_token"] = "rotated-rt-" + name
			obj["expired"] = "2026-04-01T12:00:00Z"
			obj["last_refresh"] = "2026-04-01T11:00:00Z"
			return mustJSONIndent(t, obj)
		}

		// First run crashes right when checkpointing the first credential (after
		// the acknowledged upload and its rotation landed).
		errCrash := errors.New("simulated crash before durable checkpoint")
		sourceWire, err := NewSource(t.Context(), source.endpoint())
		if err != nil {
			t.Fatal(err)
		}
		destWire, err := NewDestination(t.Context(), destination.endpoint())
		if err != nil {
			t.Fatal(err)
		}
		_, runErr := New(sourceWire, destWire, migratingDecisions()).Run(context.Background(), freshstore.AdoptionSummary{}, func(freshstore.AdoptionSummary) error {
			return errCrash
		})
		if !errors.Is(runErr, errCrash) {
			t.Fatalf("expected simulated checkpoint crash, got: %v", runErr)
		}
		if got := destination.uploadNames(); len(got) != 1 || got[0] != "01-kimi.json" {
			t.Fatalf("expected only 01-kimi.json uploaded before crash, got %v", got)
		}
		crashed, _ := destination.credential("01-kimi.json")
		if !strings.Contains(string(crashed), "rotated-rt-01-kimi.json") {
			t.Fatalf("precondition: the rotated secret must already be on the destination: %s", crashed)
		}

		// Replay from an empty summary: nothing survived the crash, so neither
		// file has upload provenance this run.
		destination.transformOnUpload = func(name string, raw []byte) []byte {
			var obj map[string]any
			_ = json.Unmarshal(raw, &obj)
			obj["access_token"] = "refreshed-at-" + name
			obj["refresh_token"] = "rotated-rt-" + name
			obj["expired"] = "2026-04-01T12:00:00Z"
			obj["last_refresh"] = "2026-04-01T11:00:00Z"
			return mustJSONIndent(t, obj)
		}
		replay := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)

		kimi := itemByName(t, replay.Summary, credentialItemName("01-kimi.json"))
		if kimi.Outcome != freshstore.AdoptionFailed || kimi.Reason != "destination_refresh_token_diverged" {
			t.Fatalf("pre-existing rotated secret without provenance must fail closed: outcome=%s reason=%q", kimi.Outcome, kimi.Reason)
		}
		if observationFor(replay, "01-kimi.json") != nil {
			t.Fatal("pre-existing rotation must not record refresh evidence")
		}
		claude := itemByName(t, replay.Summary, credentialItemName("02-claude.json"))
		if claude.Outcome != freshstore.AdoptionMigrated {
			t.Fatalf("02-claude.json: got outcome=%s reason=%q, want migrated", claude.Outcome, claude.Reason)
		}

		counts := uploadCounts(destination.uploadNames())
		if counts["01-kimi.json"] != 1 {
			t.Fatalf("the pre-existing file must never be re-uploaded: %v", counts)
		}
		if counts["02-claude.json"] != 1 {
			t.Fatalf("02-claude.json must be uploaded exactly once: %v", counts)
		}
		kimiBytes, _ := destination.credential("01-kimi.json")
		if !strings.Contains(string(kimiBytes), "rotated-rt-01-kimi.json") {
			t.Fatalf("replay clobbered the rotated token: %s", string(kimiBytes))
		}
		if replay.OAuthRefreshedCount != 1 || replay.OAuthRotatedCount != 1 {
			t.Fatalf("replay counts = %d/%d, want 1/1 (only the acknowledged upload)", replay.OAuthRefreshedCount, replay.OAuthRotatedCount)
		}
		if obs := observationFor(replay, "02-claude.json"); obs == nil || obs.PreExisting {
			t.Fatalf("02-claude.json must record a not-preexisting observation: %+v", obs)
		}
	})

	t.Run("partial success retry only uploads remaining retryable credentials", func(t *testing.T) {
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("01-kimi.json", "kimi", []byte(`{"type":"kimi","domain":"kimi.com","device_id":"dev-part-1","access_token":"km-at-1","refresh_token":"km-rt-1","expired":"2026-04-01T10:00:00Z"}`), false)
		source.seedAuthFile("02-xai.json", "xai", []byte(`{"type":"xai","sub":"xai-part-2","email":"part@x.ai","access_token":"xai-at-1","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"expired":"2026-04-01T10:00:00Z"}`), false)
		source.failDownload = map[string]bool{"02-xai.json": true}

		destination := destinationFixture(t)
		destination.transformOnUpload = func(name string, raw []byte) []byte {
			var obj map[string]any
			_ = json.Unmarshal(raw, &obj)
			obj["access_token"] = "refreshed-at-" + name
			obj["refresh_token"] = "rotated-rt-" + name
			obj["expired"] = "2026-04-01T12:00:00Z"
			obj["last_refresh"] = "2026-04-01T11:00:00Z"
			return mustJSONIndent(t, obj)
		}

		first := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
		if got := itemByName(t, first.Summary, credentialItemName("01-kimi.json")); got.Outcome != freshstore.AdoptionMigrated {
			t.Fatalf("first run 01-kimi.json = %+v, want migrated", got)
		}
		if got := itemByName(t, first.Summary, credentialItemName("02-xai.json")); got.Outcome != freshstore.AdoptionFailed || got.Reason != "download_failed" {
			t.Fatalf("first run 02-xai.json = %+v, want failed/download_failed", got)
		}

		// Recover the source download and resume from the first summary.
		source.mu.Lock()
		source.failDownload = nil
		source.mu.Unlock()

		uploadsBefore := len(destination.uploadNames())
		second := runMigrationResult(t, source, destination, first.Summary, nil)
		newUploads := destination.uploadNames()[uploadsBefore:]
		if len(newUploads) != 1 || newUploads[0] != "02-xai.json" {
			t.Fatalf("partial retry uploaded %v, want only [02-xai.json]", newUploads)
		}
		for _, name := range []string{"01-kimi.json", "02-xai.json"} {
			if got := itemByName(t, second.Summary, credentialItemName(name)); got.Outcome != freshstore.AdoptionMigrated {
				t.Fatalf("second run %s = %+v, want migrated", name, got)
			}
		}
		kimiBytes, _ := destination.credential("01-kimi.json")
		if !strings.Contains(string(kimiBytes), "rotated-rt-01-kimi.json") {
			t.Fatalf("partial retry lost the rotated kimi token: %s", string(kimiBytes))
		}
		if obs := observationFor(second, "01-kimi.json"); obs != nil {
			t.Fatalf("the settled item must not be re-observed on retry: %+v", obs)
		}
		if obs := observationFor(second, "02-xai.json"); obs == nil || !obs.RefreshTokenRotated {
			t.Fatalf("the retried upload must record its rotation: %+v", obs)
		}
	})
}

// [SAFE] CPA v8.1.29 refreshes the Codex SIWC partition independently
// of the top-level session. A PRE-EXISTING destination whose nested siwc
// refresh_token rotated must fail closed as a divergence — even when the
// TOP-LEVEL refresh_token is unchanged — with zero upload and the file untouched.
func TestPreexistingNestedSIWCRotationRefusedWithoutUpload(t *testing.T) {
	top := `"type":"codex","email":"siwc@example.com","account_id":"acct-siwc","id_token":"` + makeTestJWT(map[string]any{
		"sub":                         "auth0|siwc",
		"email":                       "siwc@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-siwc", "chatgpt_plan_type": "plus"},
	}) + `","access_token":"top-at","refresh_token":"top-rt-stable","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"`
	src := []byte(`{` + top + `,"siwc":{` + siwcSubDocument(map[string]any{
		"access_token":  "siwc-at-1",
		"refresh_token": "siwc-rt-1",
		"client_id":     "client-known",
		"scope":         "openid chatgpt.tokens.use.direct",
		"expired":       "2026-04-01T10:00:00Z",
		"last_refresh":  "2026-04-01T09:00:00Z",
	}) + `}}`)
	dst := []byte(`{` + top + `,"siwc":{` + siwcSubDocument(map[string]any{
		"access_token":  "siwc-at-2",
		"refresh_token": "siwc-rt-2",
		"client_id":     "client-known",
		"scope":         "openid chatgpt.tokens.use.direct",
		"expired":       "2026-04-01T12:00:00Z",
		"last_refresh":  "2026-04-01T11:00:00Z",
	}) + `}}`)

	got := matchCredentialDocument(src, dst, false, false)
	if got.Kind != credentialMatchRefreshTokenDiverged || !got.RefreshTokenRotated {
		t.Fatalf("pre-existing nested SIWC rotation must be a divergence: %+v", got)
	}

	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("codex-siwc.json", "codex", src, false)

	destination := destinationFixture(t)
	destination.seedAuthFile("codex-siwc.json", "codex", dst, false)

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
	item := itemByName(t, result.Summary, credentialItemName("codex-siwc.json"))
	if item.Outcome != freshstore.AdoptionFailed || item.Reason != "destination_refresh_token_diverged" {
		t.Fatalf("pre-existing nested rotation: got outcome=%s reason=%q, want failed/destination_refresh_token_diverged", item.Outcome, item.Reason)
	}
	if counts := uploadCounts(destination.uploadNames()); counts["codex-siwc.json"] != 0 {
		t.Fatalf("a pre-existing nested rotation must not be uploaded: %v", counts)
	}
	if kept, ok := destination.credential("codex-siwc.json"); !ok || string(kept) != string(dst) {
		t.Fatalf("destination bytes were modified:\ngot:  %s\nwant: %s", kept, dst)
	}
	if result.OAuthRefreshedCount != 0 || result.OAuthRotatedCount != 0 {
		t.Fatalf("a refused pre-existing file must not record refresh evidence: refreshed=%d rotated=%d", result.OAuthRefreshedCount, result.OAuthRotatedCount)
	}
}

// [SAFE] The same-run counterpart: an acknowledged upload to a name the
// destination reported absent permits legitimate nested SIWC evolution. The
// destination holds the ORIGINAL full source map (top-level plus siwc) with only
// the bounded nested token/timing fields advanced, so the whole document must be
// preserved exactly apart from those fields.
func TestAcknowledgedUploadAcceptsCodexSIWCRefresh(t *testing.T) {
	top := `"type":"codex","email":"siwc@example.com","account_id":"acct-siwc","id_token":"` + makeTestJWT(map[string]any{
		"sub":                         "auth0|siwc",
		"email":                       "siwc@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-siwc", "chatgpt_plan_type": "plus"},
	}) + `","access_token":"top-at","refresh_token":"top-rt-stable","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z","plan_type":"plus","proxy_url":"http://127.0.0.1:7890"`
	src := []byte(`{` + top + `,"siwc":{` + siwcSubDocument(map[string]any{
		"access_token":  "siwc-at-1",
		"refresh_token": "siwc-rt-1",
		"client_id":     "client-known",
		"scope":         "openid chatgpt.tokens.use.direct",
		"expired":       "2026-04-01T10:00:00Z",
		"last_refresh":  "2026-04-01T09:00:00Z",
	}) + `}}`)
	// The destination keeps the whole original map (top-level untouched) and
	// advances only the nested session fields.
	evolved := []byte(`{` + top + `,"siwc":{` + siwcSubDocument(map[string]any{
		"access_token":        "siwc-at-2",
		"refresh_token":       "siwc-rt-2",
		"client_id":           "client-known",
		"scope":               "openid chatgpt.tokens.use.direct",
		"scopes":              []string{"openid", "chatgpt.tokens.use.direct"},
		"earliest_refresh_at": "2026-04-01T11:30:00Z",
		"expired":             "2026-04-01T12:00:00Z",
		"last_refresh":        "2026-04-01T11:00:00Z",
	}) + `}}`)

	// Direct: acknowledged nested evolution is a refreshed match; unacknowledged
	// is a divergence (provenance gate).
	if got := matchCredentialDocument(src, evolved, false, true); got.Kind != credentialMatchRefreshed || !got.RefreshTokenRotated {
		t.Fatalf("acknowledged nested SIWC rotation must match refreshed: %+v", got)
	}
	if got := matchCredentialDocument(src, evolved, false, false); got.Kind != credentialMatchRefreshTokenDiverged {
		t.Fatalf("the identical nested rotation without provenance must diverge: %+v", got)
	}

	source := newFakeCPA(t, "src-key")
	source.config = map[string]any{"config-version": 8}
	source.seedAuthFile("codex-siwc.json", "codex", src, false)

	destination := destinationFixture(t)
	destination.transformOnUpload = func(_ string, _ []byte) []byte { return evolved }

	result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
	item := itemByName(t, result.Summary, credentialItemName("codex-siwc.json"))
	if item.Outcome != freshstore.AdoptionMigrated {
		t.Fatalf("acknowledged nested SIWC refresh: got outcome=%s reason=%q, want migrated", item.Outcome, item.Reason)
	}
	if obs := observationFor(result, "codex-siwc.json"); obs == nil || !obs.Refreshed || !obs.RefreshTokenRotated {
		t.Fatalf("nested rotation must be recorded: %+v", obs)
	}
	kept, ok := destination.credential("codex-siwc.json")
	if !ok || string(kept) != string(evolved) {
		t.Fatalf("the destination must hold the evolved full map verbatim:\ngot:  %s\nwant: %s", kept, evolved)
	}
	if counts := uploadCounts(destination.uploadNames()); counts["codex-siwc.json"] != 1 {
		t.Fatalf("want exactly one upload: %v", counts)
	}
}

// [SAFE] SIWC is a Codex-only partition and its schema is closed. A changed siwc
// block on another provider, or a Codex block that adds an unknown nested field
// or drops the required direct-token scope, is a mismatch — never a silent pass
// and certainly not a rotation.
func TestSIWCRejectedForWrongProviderOrForeignSchema(t *testing.T) {
	direct := "openid chatgpt.tokens.use.direct"
	codexTop := `"type":"codex","email":"siwc@example.com","account_id":"acct-siwc","access_token":"top-at","refresh_token":"top-rt-stable","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"`

	cases := []struct {
		name    string
		top     string
		srcSIWC map[string]any
		dstSIWC map[string]any
		ack     bool
	}{
		{
			name:    "claude carrying a siwc block is not eligible",
			top:     `"type":"claude","email":"c@example.com","account_uuid":"uuid-c","access_token":"top-at","refresh_token":"top-rt-stable","expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z"`,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: siwcFields("at-2", "rt-2", direct),
			ack:     true,
		},
		{
			name:    "codex unknown nested field added",
			top:     codexTop,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: withExtra(siwcFields("at-2", "rt-2", direct), "unexpected_field", "x"),
			ack:     true,
		},
		{
			name:    "codex malformed earliest_refresh_at rejected",
			top:     codexTop,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: withExtra(withExtra(siwcFields("at-2", "rt-2", direct), "expired", "2026-04-01T12:00:00Z"), "earliest_refresh_at", "not-a-timestamp"),
			ack:     true,
		},
		{
			name:    "codex scopes mismatching scope rejected",
			top:     codexTop,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: withExtra(withExtra(siwcFields("at-2", "rt-2", direct), "expired", "2026-04-01T12:00:00Z"), "scopes", []string{"openid"}),
			ack:     true,
		},
		{
			name:    "codex required direct scope dropped",
			top:     codexTop,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: siwcFields("at-2", "rt-2", "openid"),
			ack:     true,
		},
		{
			name:    "codex non-rotated foreign schema without provenance",
			top:     codexTop,
			srcSIWC: siwcFields("at-1", "rt-1", direct),
			dstSIWC: withExtra(siwcFields("at-1", "rt-1", direct), "device_fingerprint", "planted"),
			ack:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(`{` + tc.top + `,"siwc":{` + siwcSubDocument(tc.srcSIWC) + `}}`)
			dst := []byte(`{` + tc.top + `,"siwc":{` + siwcSubDocument(tc.dstSIWC) + `}}`)
			got := matchCredentialDocument(src, dst, false, tc.ack)
			if got.Kind == credentialMatchRefreshed || got.Kind == credentialMatchExact {
				t.Fatalf("foreign/wrong-provider siwc must never match: %+v", got)
			}
			if got.Kind != credentialMatchMismatch {
				t.Fatalf("want mismatch for an unproven foreign siwc schema, got %+v", got)
			}
		})
	}
}

// siwcFields builds a complete, schema-valid nested SIWC document for one
// access/refresh pair. The identity-bearing client_id and scope are part of the
// builder so a test changes exactly one field.
func siwcFields(access, refresh, scope string) map[string]any {
	return map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"client_id":     "client-known",
		"scope":         scope,
		"expired":       "2026-04-01T10:00:00Z",
		"last_refresh":  "2026-04-01T09:00:00Z",
	}
}

// withExtra returns a copy of a document with one extra key.
func withExtra(source map[string]any, key string, value any) map[string]any {
	copied := make(map[string]any, len(source)+1)
	for k, v := range source {
		copied[k] = v
	}
	copied[key] = value
	return copied
}

// siwcSubDocument renders the inner object without the surrounding braces.
func siwcSubDocument(fields map[string]any) string {
	encoded, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(string(encoded), "{"), "}")
}

func TestCodexSIWCEarliestRefreshAtSupportsJSONNumberAndRejectsInvalidValues(t *testing.T) {
	direct := "openid chatgpt.tokens.use.direct"
	codexTop := `"type":"codex","account_id":"acct_siwc","email":"user@example.com","access_token":"top-at","refresh_token":"top-rt"`
	baseSIWC := siwcSubDocument(siwcFields("at-1", "rt-1", direct))
	src := []byte(`{` + codexTop + `,"siwc":{` + baseSIWC + `}}`)

	validCases := []struct {
		name       string
		rawLiteral string
	}{
		{name: "numeric unix seconds", rawLiteral: `1794056829`},
		{name: "numeric unix milliseconds", rawLiteral: `1794056829000`},
		{name: "string unix seconds", rawLiteral: `"1794056829"`},
		{name: "rfc3339 string", rawLiteral: `"2026-04-01T11:30:00Z"`},
		{name: "cpa datetime layout", rawLiteral: `"2026-04-01 11:30:00"`},
		{name: "cpa minute layout", rawLiteral: `"2026-04-01 11:30"`},
	}
	for _, tc := range validCases {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			rotatedSIWC := siwcSubDocument(withExtra(siwcFields("at-2", "rt-2", direct), "expired", "2026-04-01T12:00:00Z"))
			dst := []byte(`{` + codexTop + `,"siwc":{` + rotatedSIWC + `,"earliest_refresh_at":` + tc.rawLiteral + `}}`)

			decoded, ok := decodeSingleCredentialObject(dst)
			if !ok {
				t.Fatalf("decodeSingleCredentialObject rejected valid JSON: %s", string(dst))
			}
			siwcObj, _ := decoded["siwc"].(map[string]any)
			if tc.rawLiteral == `1794056829` {
				if _, isNumber := siwcObj["earliest_refresh_at"].(json.Number); !isNumber {
					t.Fatalf("expected json.Number from decodeSingleCredentialObject, got %T", siwcObj["earliest_refresh_at"])
				}
			}

			got := matchCredentialDocument(src, dst, false, true)
			if got.Kind != credentialMatchRefreshed || !got.RefreshTokenRotated || got.Provider != "codex" {
				t.Fatalf("expected refreshed match for %s, got %+v", tc.rawLiteral, got)
			}

			// End-to-end executor migration when destination rotates SIWC and writes earliest_refresh_at.
			source := newFakeCPA(t, "src-key")
			source.config = map[string]any{"config-version": 8}
			source.seedAuthFile("codex-siwc-num.json", "codex", src, false)
			destination := destinationFixture(t)
			destination.transformOnUpload = func(name string, raw []byte) []byte {
				if name == "codex-siwc-num.json" {
					return dst
				}
				return raw
			}
			result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
			settled := itemByName(t, result.Summary, credentialItemName("codex-siwc-num.json"))
			if settled.Outcome != freshstore.AdoptionMigrated {
				t.Fatalf("expected AdoptionMigrated for %s, got %+v", tc.rawLiteral, settled)
			}
			obs := observationFor(result, "codex-siwc-num.json")
			if obs == nil || !obs.Refreshed || !obs.RefreshTokenRotated {
				t.Fatalf("expected refreshed+rotated observation for %s, got %+v", tc.rawLiteral, obs)
			}
		})
	}

	invalidCases := []struct {
		name       string
		rawLiteral string
	}{
		{name: "zero number", rawLiteral: `0`},
		{name: "negative number", rawLiteral: `-1794056829`},
		{name: "fractional number", rawLiteral: `1794056829.5`},
		{name: "exponent float number", rawLiteral: `1.794056829e9`},
		{name: "overflow int64 number", rawLiteral: `99999999999999999999999999999`},
		{name: "explicit null", rawLiteral: `null`},
		{name: "zero string", rawLiteral: `"0"`},
		{name: "negative string", rawLiteral: `"-1794056829"`},
		{name: "fractional string", rawLiteral: `"1794056829.5"`},
		{name: "plus prefixed string", rawLiteral: `"+1794056829"`},
		{name: "nan string", rawLiteral: `"NaN"`},
		{name: "padded timestamp string", rawLiteral: `" 1794056829 "`},
		{name: "arbitrary non-time string", rawLiteral: `"tomorrow"`},
		{name: "boolean true", rawLiteral: `true`},
	}
	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			rotatedSIWC := siwcSubDocument(withExtra(siwcFields("at-2", "rt-2", direct), "expired", "2026-04-01T12:00:00Z"))
			dst := []byte(`{` + codexTop + `,"siwc":{` + rotatedSIWC + `,"earliest_refresh_at":` + tc.rawLiteral + `}}`)
			got := matchCredentialDocument(src, dst, false, true)
			if got.Kind != credentialMatchMismatch {
				t.Fatalf("expected mismatch for invalid earliest_refresh_at %s, got %+v", tc.rawLiteral, got)
			}
		})
	}
}

func expectedAntigravityGrantBinding(refreshToken, accessToken string) string {
	rt := strings.TrimSpace(refreshToken)
	at := strings.TrimSpace(accessToken)
	if rt == "" && at == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(rt + "\x00" + at))
	return "grant:" + hex.EncodeToString(sum[:8])
}

// [SAFE] CPA v8 Antigravity refresh applies ApplyAntigravityGrant (including
// last_refresh), BindAntigravitySignatureGrant (cpa_signature_cache_grant and
// cpa_signature_cache_grant_binding), and optional paid_tier discovery/clearing.
func TestAntigravityRefreshSignatureGrantLastRefreshAndPaidTier(t *testing.T) {
	t.Run("binding hash helper matches golden CPA SHA-256 vectors", func(t *testing.T) {
		// Golden vectors computed independently from sha256(rt + "\x00" + at)[:8]:
		//   sha256("rt-sample\x00at-sample") = 753454ffd4790336...
		//   sha256("rt-only\x00")            = 169753e89148bb96...
		const (
			goldenSample = "grant:753454ffd4790336"
			goldenRTOnly = "grant:169753e89148bb96"
		)
		got := antigravitySignatureBinding("  rt-sample  ", "  at-sample  ")
		if got != goldenSample {
			t.Fatalf("antigravitySignatureBinding(rt-sample, at-sample) = %q, want golden %q", got, goldenSample)
		}
		if helperWant := expectedAntigravityGrantBinding("rt-sample", "at-sample"); helperWant != goldenSample {
			t.Fatalf("expectedAntigravityGrantBinding drifted from golden %q: got %q", goldenSample, helperWant)
		}
		if emptyAT := antigravitySignatureBinding("rt-only", ""); emptyAT != goldenRTOnly {
			t.Fatalf("antigravitySignatureBinding(empty at) = %q, want golden %q", emptyAT, goldenRTOnly)
		}
		if emptyBoth := antigravitySignatureBinding("  ", ""); emptyBoth != "" {
			t.Fatalf("antigravitySignatureBinding(empty both) = %q, want empty", emptyBoth)
		}
	})

	t.Run("first-time signature grant binding with last_refresh and paid_tier added", func(t *testing.T) {
		src := []byte(`{"type":"antigravity","email":"alice@example.com","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`)
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")
		dstBindingSameRT := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-2")
		dst := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"g1-pro-tier","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + srcBinding + `","cpa_signature_cache_grant_binding":"` + dstBindingSameRT + `"}`)

		got := matchCredentialDocument(src, dst, false, false)
		if got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated || got.Provider != "antigravity" {
			t.Fatalf("first-time antigravity refresh must match: %+v", got)
		}

		dstBindingRotated := expectedAntigravityGrantBinding("ag-rt-2", "ag-at-2")
		dstRotated := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"g1-pro-tier","access_token":"ag-at-2","refresh_token":"ag-rt-2","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + srcBinding + `","cpa_signature_cache_grant_binding":"` + dstBindingRotated + `"}`)
		if ack := matchCredentialDocument(src, dstRotated, false, true); ack.Kind != credentialMatchRefreshed || !ack.RefreshTokenRotated {
			t.Fatalf("acknowledged rotated antigravity refresh must match: %+v", ack)
		}
		if unack := matchCredentialDocument(src, dstRotated, false, false); unack.Kind != credentialMatchRefreshTokenDiverged {
			t.Fatalf("unacknowledged rotated antigravity refresh must diverge: %+v", unack)
		}
	})

	t.Run("subsequent refresh preserves retained grant while updating binding and paid_tier", func(t *testing.T) {
		retainedGrant := "grant:0123456789abcdef"
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")
		dstBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-2")
		src := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"g1-pro-tier","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z","cpa_signature_cache_grant":"` + retainedGrant + `","cpa_signature_cache_grant_binding":"` + srcBinding + `"}`)
		dst := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"g1-ultra-tier","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + retainedGrant + `","cpa_signature_cache_grant_binding":"` + dstBinding + `"}`)

		got := matchCredentialDocument(src, dst, false, false)
		if got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated {
			t.Fatalf("retained grant with updated binding and paid_tier must match: %+v", got)
		}
	})

	t.Run("legacy stale binding re-derives grant from source tokens and allows paid_tier deletion", func(t *testing.T) {
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")
		dstBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-2")
		src := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"g1-pro-tier","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:legacy0000111122","cpa_signature_cache_grant_binding":"grant:stale00001111222"}`)
		dst := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + srcBinding + `","cpa_signature_cache_grant_binding":"` + dstBinding + `"}`)

		got := matchCredentialDocument(src, dst, false, false)
		if got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated {
			t.Fatalf("stale binding re-derivation with deleted paid_tier must match: %+v", got)
		}
	})

	t.Run("manual refresh leaving signature grant untouched and advancing timestamp expired and last_refresh", func(t *testing.T) {
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")
		src := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","last_refresh":"2026-04-01T09:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + srcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dst := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + srcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)

		got := matchCredentialDocument(src, dst, false, false)
		if got.Kind != credentialMatchRefreshed {
			t.Fatalf("untouched signature grant with preserved home_binding and advancing timestamp/expired must match: %+v", got)
		}
	})

	t.Run("cpa_signature_cache_grant_home_binding cleared on valid re-bind and preserved when grant untouched", func(t *testing.T) {
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")
		dstBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-2")

		srcRetained := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + srcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dstRebound := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"grant:kept000011112222","cpa_signature_cache_grant_binding":"` + dstBinding + `"}`)
		if got := matchCredentialDocument(srcRetained, dstRebound, false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("valid retained re-bind clearing home_binding must match: %+v", got)
		}

		srcHomeOnly := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dstInitialBind := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"` + srcBinding + `","cpa_signature_cache_grant_binding":"` + dstBinding + `"}`)
		if got := matchCredentialDocument(srcHomeOnly, dstInitialBind, false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("valid initial re-bind clearing home_binding must match: %+v", got)
		}

		dstHomeOnlyPreserved := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		if got := matchCredentialDocument(srcHomeOnly, dstHomeOnlyPreserved, false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("untouched grant/binding preserving home_binding must match: %+v", got)
		}
	})

	t.Run("home-origin refresh with unchanged tokens clears home_binding only when grant and binding are valid", func(t *testing.T) {
		srcBinding := expectedAntigravityGrantBinding("ag-rt-1", "ag-at-1")

		srcRetained := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"` + srcBinding + `","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dstSameTokensClearedHome := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"` + srcBinding + `"}`)
		if got := matchCredentialDocument(srcRetained, dstSameTokensClearedHome, false, false); got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated {
			t.Fatalf("home-origin refresh with unchanged tokens clearing home_binding must match refreshed: %+v", got)
		}

		// Without a genuine refresh (frozen timestamp/expired), clearing home_binding must fail closed.
		dstFrozenClearedHome := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"` + srcBinding + `"}`)
		if got := matchCredentialDocument(srcRetained, dstFrozenClearedHome, false, true); got.Kind != credentialMatchMismatch {
			t.Fatalf("clearing home_binding without token refresh advancement must fail closed, got %+v", got)
		}

		// Clearing home_binding alongside valid capability hints while timestamp/expired are frozen must also fail closed.
		dstFrozenClearedHomeWithHints := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"` + srcBinding + `","antigravity_capability_hints":{"model_ids":["gemini-2.5-pro"],"project_id":"proj-1"}}`)
		if got := matchCredentialDocument(srcRetained, dstFrozenClearedHomeWithHints, false, true); got.Kind != credentialMatchMismatch {
			t.Fatalf("clearing home_binding with frozen timestamps plus capability hints must fail closed, got %+v", got)
		}

		// Clearing home_binding on refresh when grant/binding are absent must fail closed.
		srcHomeOnly := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dstDroppedHomeWithoutBind := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`)
		if got := matchCredentialDocument(srcHomeOnly, dstDroppedHomeWithoutBind, false, true); got.Kind != credentialMatchMismatch {
			t.Fatalf("clearing home_binding without valid grant/binding must fail closed, got %+v", got)
		}

		// Clearing home_binding on refresh while keeping a stale binding must fail closed.
		srcStaleBind := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"grant:deadbeefdeadbeef","cpa_signature_cache_grant_home_binding":"home-bind:1111222233334444"}`)
		dstStaleBindClearedHome := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z","cpa_signature_cache_grant":"home-grant:0011223344556677","cpa_signature_cache_grant_binding":"grant:deadbeefdeadbeef"}`)
		if got := matchCredentialDocument(srcStaleBind, dstStaleBindClearedHome, false, true); got.Kind != credentialMatchMismatch {
			t.Fatalf("clearing home_binding with stale grant binding must fail closed, got %+v", got)
		}
	})

	t.Run("untouched legacy empty paid_tier preserved across refresh", func(t *testing.T) {
		src := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`)
		dst := []byte(`{"type":"antigravity","email":"alice@example.com","project_id":"proj-1","paid_tier":"","access_token":"ag-at-2","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775041200000,"expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`)
		if got := matchCredentialDocument(src, dst, false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("untouched legacy empty paid_tier must match: %+v", got)
		}
	})

	t.Run("end-to-end cpa-import upload with immediate antigravity refresh", func(t *testing.T) {
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		srcRaw := []byte(`{"type":"antigravity","email":"alice@example.com","access_token":"ag-at-1","refresh_token":"ag-rt-1","expires_in":3599,"timestamp":1775039760000,"expired":"2026-04-01T10:00:00Z"}`)
		source.seedAuthFile("antigravity-alice.json", "antigravity", srcRaw, false)

		destination := destinationFixture(t)
		destination.transformOnUpload = func(_ string, raw []byte) []byte {
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatalf("decode upload body: %v", err)
			}
			oldRT, _ := obj["refresh_token"].(string)
			oldAT, _ := obj["access_token"].(string)
			newAT := "ag-at-2"
			newRT := "ag-rt-2"
			obj["access_token"] = newAT
			obj["refresh_token"] = newRT
			obj["expires_in"] = 3599
			obj["timestamp"] = int64(1775041200000)
			obj["expired"] = "2026-04-01T12:00:00Z"
			obj["last_refresh"] = "2026-04-01T11:00:00Z"
			obj["project_id"] = "proj-discovered"
			obj["paid_tier"] = "g1-pro-tier"
			obj["cpa_signature_cache_grant"] = expectedAntigravityGrantBinding(oldRT, oldAT)
			obj["cpa_signature_cache_grant_binding"] = expectedAntigravityGrantBinding(newRT, newAT)
			return mustJSONIndent(t, obj)
		}

		result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("antigravity-alice.json"))
		if item.Outcome != freshstore.AdoptionMigrated || item.Reason != "" {
			t.Fatalf("acknowledged antigravity refresh must migrate: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
		obs := observationFor(result, "antigravity-alice.json")
		if obs == nil || !obs.Refreshed || !obs.RefreshTokenRotated || obs.Provider != "antigravity" {
			t.Fatalf("observation = %+v, want refreshed+rotated+antigravity", obs)
		}
	})
}

// [SAFE] Claude SyncClaudePlanMetadata can add, update, or clear
// organization_type and rate_limit_tier during refresh, while RefreshXAI
// preserves and trims an existing HTTPS token_endpoint.
func TestClaudePlanMetadataEvolutionAndXAITokenEndpoint(t *testing.T) {
	t.Run("claude organization_type and rate_limit_tier added updated and cleared", func(t *testing.T) {
		baseSrc := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`
		dstAdded := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"claude_max","rate_limit_tier":"default_claude_max_20x","access_token":"cl-at-2","refresh_token":"cl-rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(baseSrc), []byte(dstAdded), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("claude adding organization_type and rate_limit_tier must match: %+v", got)
		}

		srcWithPlan := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"claude_pro","rate_limit_tier":"default_claude_pro","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`
		dstUpdated := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"claude_max","rate_limit_tier":"default_claude_max_5x","access_token":"cl-at-2","refresh_token":"cl-rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcWithPlan), []byte(dstUpdated), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("claude updating organization_type and rate_limit_tier must match: %+v", got)
		}

		dstClearedTier := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"claude_enterprise","access_token":"cl-at-2","refresh_token":"cl-rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcWithPlan), []byte(dstClearedTier), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("claude clearing stale rate_limit_tier must match: %+v", got)
		}

		dstClearedBoth := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","access_token":"cl-at-2","refresh_token":"cl-rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcWithPlan), []byte(dstClearedBoth), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("claude clearing both plan fields on authoritative profile must match: %+v", got)
		}

		srcEmptyPlan := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"","rate_limit_tier":"","access_token":"cl-at-1","refresh_token":"cl-rt-1","expired":"2026-04-01T10:00:00Z"}`
		dstEmptyPlan := `{"type":"claude","email":"alice@example.com","account_uuid":"uuid-alice","organization_uuid":"org-1","organization_type":"","rate_limit_tier":"","access_token":"cl-at-2","refresh_token":"cl-rt-1","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcEmptyPlan), []byte(dstEmptyPlan), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("claude preserving untouched legacy empty plan fields must match: %+v", got)
		}
	})

	t.Run("xai token_endpoint preserved and whitespace-normalized end to end", func(t *testing.T) {
		srcPreserved := `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"xai-at-1","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`
		dstPreserved := `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"xai-at-2","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://auth.x.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcPreserved), []byte(dstPreserved), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("xai preserved token_endpoint must match: %+v", got)
		}

		srcApex := `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"xai-at-1","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://x.ai/oauth/token","expired":"2026-04-01T10:00:00Z"}`
		dstApex := `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"xai-at-2","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"https://x.ai/oauth/token","expired":"2026-04-01T12:00:00Z","last_refresh":"2026-04-01T11:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcApex), []byte(dstApex), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("xai apex x.ai token_endpoint must match: %+v", got)
		}

		srcTrimSrc := `{"type":"xai","sub":"xai-alice","email":"alice@x.ai","access_token":"xai-at-1","refresh_token":"xai-rt-1","token_type":"Bearer","expires_in":3600,"token_endpoint":"  https://auth.x.ai/oauth/token  ","expired":"2026-04-01T10:00:00Z"}`
		if got := matchCredentialDocument([]byte(srcTrimSrc), []byte(dstPreserved), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("xai whitespace-normalized token_endpoint must match: %+v", got)
		}
		if validateXAITokenEndpoint(
			map[string]any{"token_endpoint": "https://auth.x.ai/oauth/token"},
			map[string]any{"token_endpoint": "https://other.example/oauth/token"},
		) {
			t.Fatal("validateXAITokenEndpoint must reject endpoint redirection")
		}
		for _, badEndpoint := range []string{
			"https://other.example/oauth/token",
			"https://user:pass@auth.x.ai/oauth/token",
			"https://auth.x.ai/oauth/token?x=1",
			"https://auth.x.ai/oauth/token?",
			"https://auth.x.ai/oauth/token#frag",
			"https://auth.x.ai/oauth/token#",
			"https:auth.x.ai/oauth/token",
			"https://.x.ai/oauth/token",
			"/oauth/token",
		} {
			if validateXAITokenEndpoint(
				map[string]any{"token_endpoint": badEndpoint},
				map[string]any{"token_endpoint": badEndpoint},
			) {
				t.Fatalf("validateXAITokenEndpoint must reject %q", badEndpoint)
			}
		}

		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("xai-alice.json", "xai", []byte(srcTrimSrc), false)

		destination := destinationFixture(t)
		destination.transformOnUpload = func(_ string, raw []byte) []byte {
			var obj map[string]any
			_ = json.Unmarshal(raw, &obj)
			obj["access_token"] = "xai-at-2"
			obj["refresh_token"] = "xai-rt-2"
			obj["token_endpoint"] = strings.TrimSpace(obj["token_endpoint"].(string))
			obj["expired"] = "2026-04-01T12:00:00Z"
			obj["last_refresh"] = "2026-04-01T11:00:00Z"
			return mustJSONIndent(t, obj)
		}
		result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("xai-alice.json"))
		if item.Outcome != freshstore.AdoptionMigrated || item.Reason != "" {
			t.Fatalf("acknowledged xai refresh with trimmed token_endpoint must migrate: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
	})
}

func richAntigravityCapabilityHints(projectID string) map[string]any {
	hints := map[string]any{
		"model_ids":             []any{"gemini-2.5-pro", "gemini-3.5-flash"},
		"unavailable_model_ids": []any{"gemini-legacy-preview"},
		"endpoint":              "https://daily-cloudcode-pa.googleapis.com",
		"route_fingerprint":     "route-fp-v1",
		"grant_fingerprint":     "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"updated_at":            "2026-04-01T10:05:00Z",
		"expires_at":            "2026-04-01T16:05:00Z",
		"web_search_model_ids":  []any{"gemini-2.5-pro"},
		"thinking_web_search":   map[string]any{"gemini-2.5-pro": true},
		"deprecated_model_reroutes": map[string]any{
			"gemini-2.0-pro": "gemini-2.5-pro",
		},
		"deprecated_model_enums": map[string]any{
			"gemini-2.0-pro": "MODEL_PLACEHOLDER_M100",
		},
		"adaptiveThinkingModelIds":                     []any{"gemini-2.5-pro"},
		"thoughtCirculationModelIds":                   []any{"gemini-2.5-pro"},
		"deferredToolLoadingModelIds":                  []any{"gemini-2.5-pro"},
		"midConversationDeveloperInstructionsModelIds": []any{"gemini-2.5-pro"},
		"modelThinkingLevels": map[string]any{
			"gemini-2.5-pro":   "high",
			"gemini-3.5-flash": "max",
		},
		"aicode_experiences": map[string]any{
			"gemini-2.5-pro": "exp-agent-default",
		},
		"aicode_user_tier":          "g1-pro-tier",
		"aicode_user_tier_endpoint": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"aicode_experiment_flags": map[string]any{
			"enable_aicode_surface": true,
			"enable_preprod":        false,
		},
		"aicode_catalog_endpoint": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"aicode_flags_loaded":     true,
		"tieredModelIds": map[string]any{
			"flashLite": []any{"gemini-3.5-flash-lite"},
			"flash":     []any{"gemini-3.5-flash"},
			"pro":       []any{"gemini-2.5-pro"},
		},
		"aicode_surface_config": map[string]any{
			"imageGenerationExperiences": map[string]any{
				"experienceNames":   []any{"exp-img-1"},
				"defaultExperience": "exp-img-1",
			},
			"commitMessageExperiences": map[string]any{
				"defaultExperience": "exp-commit-1",
			},
			"webSearchExperiences": map[string]any{
				"experienceNames": []any{"exp-search-1", "exp-search-2"},
			},
			"agentExperiences": map[string]any{
				"experienceNames":   []any{"exp-agent-default"},
				"defaultExperience": "exp-agent-default",
			},
			"tieredFlashLiteExperiences": map[string]any{
				"defaultExperience": "exp-fl",
			},
			"tieredFlashExperiences": map[string]any{
				"defaultExperience": "exp-f",
			},
			"tieredProExperiences": map[string]any{
				"defaultExperience": "exp-p",
			},
			"audioTranscriptionExperiences": map[string]any{
				"experienceNames": []any{"exp-audio-1"},
			},
		},
	}
	if projectID != "" {
		hints["project_id"] = projectID
	}
	return hints
}

func baseAntigravityDoc() map[string]any {
	return map[string]any{
		"type":          "antigravity",
		"email":         "alice@example.com",
		"project_id":    "proj-1",
		"access_token":  "ag-at-1",
		"refresh_token": "ag-rt-1",
		"expires_in":    3599,
		"timestamp":     int64(1775039760000),
		"expired":       "2026-04-01T10:00:00Z",
		"proxy_url":     "http://127.0.0.1:7890",
	}
}

func refreshedAntigravityDoc(rotateRT bool) map[string]any {
	doc := baseAntigravityDoc()
	oldRT := doc["refresh_token"].(string)
	oldAT := doc["access_token"].(string)
	newAT := "ag-at-2"
	newRT := oldRT
	if rotateRT {
		newRT = "ag-rt-2"
	}
	doc["access_token"] = newAT
	doc["refresh_token"] = newRT
	doc["timestamp"] = int64(1775041200000)
	doc["expired"] = "2026-04-01T12:00:00Z"
	doc["last_refresh"] = "2026-04-01T11:00:00Z"
	doc["cpa_signature_cache_grant"] = expectedAntigravityGrantBinding(oldRT, oldAT)
	doc["cpa_signature_cache_grant_binding"] = expectedAntigravityGrantBinding(newRT, newAT)
	return doc
}

// [SAFE] CPA v8's async Antigravity capability probe persists
// antigravity_capability_hints (or JSON null on strict AICode denial) both with
// and without an OAuth token refresh. Hints-only writes settle as exact without
// inflating OAuthRefreshedCount, while malformed, cross-project, foreign-provider,
// or unrefreshed credential mutations fail closed.
func TestAntigravityCapabilityHintsEvolutionAndValidation(t *testing.T) {
	t.Run("hints-only async probe without token refresh passes read-back, retry/resume, and post-disable", func(t *testing.T) {
		srcRaw := mustJSONIndent(t, baseAntigravityDoc())
		dstObj := baseAntigravityDoc()
		dstObj["antigravity_capability_hints"] = richAntigravityCapabilityHints("proj-1")
		dstRaw := mustJSONIndent(t, dstObj)

		for _, ack := range []bool{false, true} {
			got := matchCredentialDocument(srcRaw, dstRaw, false, ack)
			if got.Kind != credentialMatchExact || got.Provider != "antigravity" || got.RefreshTokenRotated {
				t.Fatalf("acknowledgedUpload=%v: hints-only evolution must match exact without refresh, got %+v", ack, got)
			}
		}

		// Known-empty catalog (model_ids: []) is valid per BuildPersistedAntigravityCapabilityHints.
		emptyCatalogObj := baseAntigravityDoc()
		emptyCatalogObj["antigravity_capability_hints"] = map[string]any{"model_ids": []any{}}
		if got := matchCredentialDocument(srcRaw, mustJSONIndent(t, emptyCatalogObj), false, false); got.Kind != credentialMatchExact {
			t.Fatalf("empty model_ids array must match exact, got %+v", got)
		}

		// End-to-end immediate read-back after upload (no token refresh).
		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("antigravity-fresh.json", "antigravity", srcRaw, false)

		destination := destinationFixture(t)
		destination.transformOnUpload = func(name string, raw []byte) []byte {
			if name != "antigravity-fresh.json" {
				return raw
			}
			return dstRaw
		}
		result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("antigravity-fresh.json"))
		if item.Outcome != freshstore.AdoptionMigrated || item.Reason != "" {
			t.Fatalf("immediate read-back with hints-only probe must migrate: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
		if item.SourceSHA256 == item.DestinationSHA256 {
			t.Fatalf("digests must record distinct observed source and destination bytes: %s", item.SourceSHA256)
		}
		if result.OAuthRefreshedCount != 0 || result.OAuthRotatedCount != 0 || observationFor(result, "antigravity-fresh.json") != nil {
			t.Fatalf("hints-only probe must not emit OAuth refresh telemetry: refreshed=%d rotated=%d obs=%+v",
				result.OAuthRefreshedCount, result.OAuthRotatedCount, observationFor(result, "antigravity-fresh.json"))
		}
		if counts := uploadCounts(destination.uploadNames()); counts["antigravity-fresh.json"] != 1 {
			t.Fatalf("want exactly one upload, got %v", counts)
		}

		// End-to-end lost upload reply with hints-only probe still settles as migrated without resending.
		destinationLostReply := destinationFixture(t)
		destinationLostReply.lostUploadBody = true
		destinationLostReply.transformOnUpload = func(name string, raw []byte) []byte {
			if name != "antigravity-fresh.json" {
				return raw
			}
			return dstRaw
		}
		lostReplyResult := runMigrationResult(t, source, destinationLostReply, freshstore.AdoptionSummary{}, nil)
		lostReplyItem := itemByName(t, lostReplyResult.Summary, credentialItemName("antigravity-fresh.json"))
		if lostReplyItem.Outcome != freshstore.AdoptionMigrated || lostReplyItem.Reason != "" {
			t.Fatalf("lost upload reply with hints-only probe must migrate: outcome=%s reason=%q", lostReplyItem.Outcome, lostReplyItem.Reason)
		}
		if counts := uploadCounts(destinationLostReply.uploadNames()); counts["antigravity-fresh.json"] != 1 {
			t.Fatalf("lost upload reply must never resend: %v", counts)
		}
		if lostReplyResult.OAuthRefreshedCount != 0 || lostReplyResult.OAuthRotatedCount != 0 {
			t.Fatalf("lost upload reply hints-only must not count refresh: refreshed=%d rotated=%d",
				lostReplyResult.OAuthRefreshedCount, lostReplyResult.OAuthRotatedCount)
		}

		// End-to-end retry/resume when destination already holds the probed file.
		destinationResume := destinationFixture(t)
		destinationResume.seedAuthFile("antigravity-fresh.json", "antigravity", dstRaw, false)
		resumeResult := runMigrationResult(t, source, destinationResume, freshstore.AdoptionSummary{}, nil)
		resumeItem := itemByName(t, resumeResult.Summary, credentialItemName("antigravity-fresh.json"))
		if resumeItem.Outcome != freshstore.AdoptionMigrated || resumeItem.Reason != "" {
			t.Fatalf("retry/resume with pre-existing probed file must migrate: outcome=%s reason=%q", resumeItem.Outcome, resumeItem.Reason)
		}
		if len(destinationResume.uploadNames()) != 0 {
			t.Fatalf("retry/resume must not re-upload pre-existing hints-only file: %v", destinationResume.uploadNames())
		}
		if resumeResult.OAuthRefreshedCount != 0 || resumeResult.OAuthRotatedCount != 0 {
			t.Fatalf("retry/resume hints-only must not count refresh: refreshed=%d rotated=%d",
				resumeResult.OAuthRefreshedCount, resumeResult.OAuthRotatedCount)
		}

		// End-to-end post-disable read-back when destination writes hints and disabled=true.
		sourceDisabled := newFakeCPA(t, "src-key")
		sourceDisabled.config = map[string]any{"config-version": 8}
		sourceDisabled.seedAuthFile("antigravity-disabled.json", "antigravity", srcRaw, true)
		destinationDisabled := destinationFixture(t)
		destinationDisabled.transformOnUpload = func(name string, raw []byte) []byte {
			if name != "antigravity-disabled.json" {
				return raw
			}
			return dstRaw
		}
		destinationDisabled.transformOnStatusPatch = func(name string, raw []byte, disabled bool) []byte {
			if name != "antigravity-disabled.json" {
				return raw
			}
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatalf("decode status-patch body: %v", err)
			}
			obj["disabled"] = disabled
			return mustJSONIndent(t, obj)
		}
		disabledResult := runMigrationResult(t, sourceDisabled, destinationDisabled, freshstore.AdoptionSummary{}, nil)
		disabledItem := itemByName(t, disabledResult.Summary, credentialItemName("antigravity-disabled.json"))
		if disabledItem.Outcome != freshstore.AdoptionMigrated || disabledItem.Reason != "" {
			t.Fatalf("post-disable read-back with hints-only probe must migrate: outcome=%s reason=%q", disabledItem.Outcome, disabledItem.Reason)
		}
		if disabledResult.OAuthRefreshedCount != 0 || disabledResult.OAuthRotatedCount != 0 {
			t.Fatalf("post-disable hints-only must not count refresh: refreshed=%d rotated=%d",
				disabledResult.OAuthRefreshedCount, disabledResult.OAuthRotatedCount)
		}
	})

	t.Run("strict AICode denial persisting null antigravity_capability_hints without refresh passes", func(t *testing.T) {
		srcNoHints := mustJSONIndent(t, baseAntigravityDoc())
		srcWithHintsObj := baseAntigravityDoc()
		srcWithHintsObj["antigravity_capability_hints"] = richAntigravityCapabilityHints("proj-1")
		srcWithHints := mustJSONIndent(t, srcWithHintsObj)

		dstNullObj := baseAntigravityDoc()
		dstNullObj["antigravity_capability_hints"] = nil
		dstNull := mustJSONIndent(t, dstNullObj)

		for _, tc := range []struct {
			name string
			src  []byte
		}{
			{"absent to null", srcNoHints},
			{"object cleared to null", srcWithHints},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, ack := range []bool{false, true} {
					got := matchCredentialDocument(tc.src, dstNull, false, ack)
					if got.Kind != credentialMatchExact || got.Provider != "antigravity" {
						t.Fatalf("acknowledgedUpload=%v: null capability hints must match exact, got %+v", ack, got)
					}
				}
			})
		}

		source := newFakeCPA(t, "src-key")
		source.config = map[string]any{"config-version": 8}
		source.seedAuthFile("antigravity-denied.json", "antigravity", srcNoHints, false)
		destination := destinationFixture(t)
		destination.transformOnUpload = func(_ string, _ []byte) []byte { return dstNull }
		result := runMigrationResult(t, source, destination, freshstore.AdoptionSummary{}, nil)
		item := itemByName(t, result.Summary, credentialItemName("antigravity-denied.json"))
		if item.Outcome != freshstore.AdoptionMigrated || item.Reason != "" {
			t.Fatalf("strict AICode denial null hints must migrate: outcome=%s reason=%q", item.Outcome, item.Reason)
		}
		if result.OAuthRefreshedCount != 0 || result.OAuthRotatedCount != 0 {
			t.Fatalf("null hints without refresh must not emit refresh count: refreshed=%d rotated=%d",
				result.OAuthRefreshedCount, result.OAuthRotatedCount)
		}
	})

	t.Run("antigravity OAuth refresh adding, updating, nulling, or preserving capability hints passes", func(t *testing.T) {
		srcNoHints := mustJSONIndent(t, baseAntigravityDoc())
		srcOldHintsObj := baseAntigravityDoc()
		srcOldHintsObj["antigravity_capability_hints"] = map[string]any{
			"model_ids":  []any{"gemini-2.0-pro"},
			"project_id": "proj-1",
		}
		srcOldHints := mustJSONIndent(t, srcOldHintsObj)

		srcLegacyHintsObj := baseAntigravityDoc()
		srcLegacyHintsObj["antigravity_capability_hints"] = map[string]any{
			"legacy_unstructured": "preserved-verbatim",
		}
		srcLegacyHints := mustJSONIndent(t, srcLegacyHintsObj)

		dstAddedObj := refreshedAntigravityDoc(false)
		dstAddedObj["antigravity_capability_hints"] = richAntigravityCapabilityHints("proj-1")
		dstAdded := mustJSONIndent(t, dstAddedObj)
		if got := matchCredentialDocument(srcNoHints, dstAdded, false, false); got.Kind != credentialMatchRefreshed || got.RefreshTokenRotated {
			t.Fatalf("refresh adding rich hints must match refreshed: %+v", got)
		}

		dstRotatedAddedObj := refreshedAntigravityDoc(true)
		dstRotatedAddedObj["antigravity_capability_hints"] = richAntigravityCapabilityHints("proj-1")
		dstRotatedAdded := mustJSONIndent(t, dstRotatedAddedObj)
		if got := matchCredentialDocument(srcNoHints, dstRotatedAdded, false, true); got.Kind != credentialMatchRefreshed || !got.RefreshTokenRotated {
			t.Fatalf("acknowledged rotated refresh adding rich hints must match refreshed+rotated: %+v", got)
		}

		if got := matchCredentialDocument(srcOldHints, dstAdded, false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("refresh updating hints must match refreshed: %+v", got)
		}

		dstNullObj := refreshedAntigravityDoc(false)
		dstNullObj["antigravity_capability_hints"] = nil
		if got := matchCredentialDocument(srcOldHints, mustJSONIndent(t, dstNullObj), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("refresh setting hints to null must match refreshed: %+v", got)
		}

		dstPreservedLegacyObj := refreshedAntigravityDoc(false)
		dstPreservedLegacyObj["antigravity_capability_hints"] = map[string]any{
			"legacy_unstructured": "preserved-verbatim",
		}
		if got := matchCredentialDocument(srcLegacyHints, mustJSONIndent(t, dstPreservedLegacyObj), false, false); got.Kind != credentialMatchRefreshed {
			t.Fatalf("refresh preserving untouched legacy hints must match refreshed: %+v", got)
		}
	})

	t.Run("invalid antigravity_capability_hints shapes fail closed both without refresh and during refresh", func(t *testing.T) {
		srcNoHints := mustJSONIndent(t, baseAntigravityDoc())
		srcWithHintsObj := baseAntigravityDoc()
		srcWithHintsObj["antigravity_capability_hints"] = richAntigravityCapabilityHints("proj-1")
		srcWithHints := mustJSONIndent(t, srcWithHintsObj)

		badHintsCases := []struct {
			name  string
			hints any
		}{
			{
				name: "unknown extra key",
				hints: map[string]any{
					"model_ids":   []any{"gemini-2.5-pro"},
					"unknown_key": "unexpected",
				},
			},
			{
				name: "conflicting project_id",
				hints: map[string]any{
					"model_ids":  []any{"gemini-2.5-pro"},
					"project_id": "proj-other",
				},
			},
			{
				name: "missing model_ids",
				hints: map[string]any{
					"project_id": "proj-1",
				},
			},
			{
				name: "null model_ids",
				hints: map[string]any{
					"model_ids": nil,
				},
			},
			{
				name: "non-array model_ids",
				hints: map[string]any{
					"model_ids": "gemini-2.5-pro",
				},
			},
			{
				name: "non-string element in model_ids",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro", 42},
				},
			},
			{
				name: "empty string element in model_ids",
				hints: map[string]any{
					"model_ids": []any{""},
				},
			},
			{
				name: "non-string element in web_search_model_ids",
				hints: map[string]any{
					"model_ids":            []any{"gemini-2.5-pro"},
					"web_search_model_ids": []any{true},
				},
			},
			{
				name: "non-RFC3339 updated_at",
				hints: map[string]any{
					"model_ids":  []any{"gemini-2.5-pro"},
					"updated_at": "2026-04-01 10:05:00",
				},
			},
			{
				name: "non-RFC3339 expires_at",
				hints: map[string]any{
					"model_ids":  []any{"gemini-2.5-pro"},
					"expires_at": "not-a-timestamp",
				},
			},
			{
				name: "non-HTTPS endpoint",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"endpoint":  "http://daily-cloudcode-pa.googleapis.com",
				},
			},
			{
				name: "endpoint with userinfo",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"endpoint":  "https://user:pass@daily-cloudcode-pa.googleapis.com",
				},
			},
			{
				name: "endpoint with trailing slash",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"endpoint":  "https://daily-cloudcode-pa.googleapis.com/",
				},
			},
			{
				name: "endpoint with query",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"endpoint":  "https://daily-cloudcode-pa.googleapis.com?foo=bar",
				},
			},
			{
				name: "endpoint with empty host",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"endpoint":  "https://",
				},
			},
			{
				name: "thinking_web_search non-bool value",
				hints: map[string]any{
					"model_ids":           []any{"gemini-2.5-pro"},
					"thinking_web_search": map[string]any{"gemini-2.5-pro": "yes"},
				},
			},
			{
				name: "deprecated_model_reroutes self-reroute",
				hints: map[string]any{
					"model_ids":                 []any{"gemini-2.5-pro"},
					"deprecated_model_reroutes": map[string]any{"gemini-2.5-pro": "gemini-2.5-pro"},
				},
			},
			{
				name: "modelThinkingLevels invalid thinking level",
				hints: map[string]any{
					"model_ids":           []any{"gemini-2.5-pro"},
					"modelThinkingLevels": map[string]any{"gemini-2.5-pro": "turbo"},
				},
			},
			{
				name: "aicode_flags_loaded non-bool",
				hints: map[string]any{
					"model_ids":           []any{"gemini-2.5-pro"},
					"aicode_flags_loaded": "true",
				},
			},
			{
				name: "tieredModelIds empty object",
				hints: map[string]any{
					"model_ids":      []any{"gemini-2.5-pro"},
					"tieredModelIds": map[string]any{},
				},
			},
			{
				name: "tieredModelIds unknown tier key",
				hints: map[string]any{
					"model_ids":      []any{"gemini-2.5-pro"},
					"tieredModelIds": map[string]any{"ultra": []any{"gemini-2.5-pro"}},
				},
			},
			{
				name: "tieredModelIds empty tier list",
				hints: map[string]any{
					"model_ids":      []any{"gemini-2.5-pro"},
					"tieredModelIds": map[string]any{"pro": []any{}},
				},
			},
			{
				name: "aicode_surface_config empty object",
				hints: map[string]any{
					"model_ids":             []any{"gemini-2.5-pro"},
					"aicode_surface_config": map[string]any{},
				},
			},
			{
				name: "aicode_surface_config unknown surface key",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"aicode_surface_config": map[string]any{
						"unknownSurface": map[string]any{"defaultExperience": "exp-1"},
					},
				},
			},
			{
				name: "aicode_surface_config empty experience group",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"aicode_surface_config": map[string]any{
						"agentExperiences": map[string]any{},
					},
				},
			},
			{
				name: "aicode_surface_config unknown group key",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"aicode_surface_config": map[string]any{
						"agentExperiences": map[string]any{
							"defaultExperience": "exp-1",
							"extraKey":          "bad",
						},
					},
				},
			},
			{
				name: "aicode_surface_config empty experienceNames",
				hints: map[string]any{
					"model_ids": []any{"gemini-2.5-pro"},
					"aicode_surface_config": map[string]any{
						"agentExperiences": map[string]any{
							"experienceNames": []any{},
						},
					},
				},
			},
			{
				name:  "non-object hints scalar",
				hints: "not-an-object",
			},
		}

		for _, tc := range badHintsCases {
			t.Run("no_refresh/"+tc.name, func(t *testing.T) {
				dstObj := baseAntigravityDoc()
				dstObj["antigravity_capability_hints"] = tc.hints
				got := matchCredentialDocument(srcNoHints, mustJSONIndent(t, dstObj), false, true)
				if got.Kind != credentialMatchMismatch {
					t.Fatalf("bad hints without refresh (%s) must mismatch, got %+v", tc.name, got)
				}
			})
			t.Run("with_refresh/"+tc.name, func(t *testing.T) {
				dstObj := refreshedAntigravityDoc(false)
				dstObj["antigravity_capability_hints"] = tc.hints
				got := matchCredentialDocument(srcNoHints, mustJSONIndent(t, dstObj), false, true)
				if got.Kind != credentialMatchMismatch {
					t.Fatalf("bad hints during refresh (%s) must mismatch, got %+v", tc.name, got)
				}
			})
		}

		// Deleting antigravity_capability_hints when present in src fails closed
		// (CPA persists null on clear rather than removing the key).
		t.Run("deleting existing hints fails closed without refresh and during refresh", func(t *testing.T) {
			if got := matchCredentialDocument(srcWithHints, srcNoHints, false, true); got.Kind != credentialMatchMismatch {
				t.Fatalf("deleting hints without refresh must mismatch, got %+v", got)
			}
			if got := matchCredentialDocument(srcWithHints, mustJSONIndent(t, refreshedAntigravityDoc(false)), false, true); got.Kind != credentialMatchMismatch {
				t.Fatalf("deleting hints during refresh must mismatch, got %+v", got)
			}
		})
	})

	t.Run("non-antigravity and apikey credentials reject antigravity_capability_hints", func(t *testing.T) {
		validHints := richAntigravityCapabilityHints("")
		cases := []struct {
			name string
			src  map[string]any
			dst  map[string]any
		}{
			{
				name: "codex hints-only",
				src: map[string]any{
					"type": "codex", "email": "u@example.com", "account_id": "acct-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
				},
				dst: map[string]any{
					"type": "codex", "email": "u@example.com", "account_id": "acct-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
					"antigravity_capability_hints": validHints,
				},
			},
			{
				name: "codex during refresh",
				src: map[string]any{
					"type": "codex", "email": "u@example.com", "account_id": "acct-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
				},
				dst: map[string]any{
					"type": "codex", "email": "u@example.com", "account_id": "acct-1",
					"access_token": "at-2", "refresh_token": "rt-1", "expired": "2026-04-01T12:00:00Z",
					"last_refresh":                 "2026-04-01T11:00:00Z",
					"antigravity_capability_hints": validHints,
				},
			},
			{
				name: "claude hints-only",
				src: map[string]any{
					"type": "claude", "email": "u@example.com", "account_uuid": "uuid-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
				},
				dst: map[string]any{
					"type": "claude", "email": "u@example.com", "account_uuid": "uuid-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
					"antigravity_capability_hints": validHints,
				},
			},
			{
				name: "claude during refresh",
				src: map[string]any{
					"type": "claude", "email": "u@example.com", "account_uuid": "uuid-1",
					"access_token": "at-1", "refresh_token": "rt-1", "expired": "2026-04-01T10:00:00Z",
				},
				dst: map[string]any{
					"type": "claude", "email": "u@example.com", "account_uuid": "uuid-1",
					"access_token": "at-2", "refresh_token": "rt-1", "expired": "2026-04-01T12:00:00Z",
					"last_refresh":                 "2026-04-01T11:00:00Z",
					"antigravity_capability_hints": validHints,
				},
			},
			{
				name: "antigravity apikey credential",
				src: map[string]any{
					"type": "antigravity", "auth_kind": "apikey", "api_key": "sk-1",
				},
				dst: map[string]any{
					"type": "antigravity", "auth_kind": "apikey", "api_key": "sk-1",
					"antigravity_capability_hints": validHints,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := matchCredentialDocument(mustJSONIndent(t, tc.src), mustJSONIndent(t, tc.dst), false, true)
				if got.Kind != credentialMatchMismatch {
					t.Fatalf("%s must fail closed with mismatch, got %+v", tc.name, got)
				}
			})
		}
	})

	t.Run("unrelated token, anchor, or config mutation alongside valid hints fails closed", func(t *testing.T) {
		srcRaw := mustJSONIndent(t, baseAntigravityDoc())
		validHints := richAntigravityCapabilityHints("proj-1")

		cases := []struct {
			name   string
			mutate func(map[string]any)
			want   credentialMatchKind
		}{
			{
				name: "access_token changed without timestamp advancement",
				mutate: func(obj map[string]any) {
					obj["access_token"] = "ag-at-mutated"
					obj["antigravity_capability_hints"] = validHints
				},
				want: credentialMatchMismatch,
			},
			{
				name: "proxy_url changed alongside valid hints",
				mutate: func(obj map[string]any) {
					obj["proxy_url"] = "http://127.0.0.1:9999"
					obj["antigravity_capability_hints"] = validHints
				},
				want: credentialMatchMismatch,
			},
			{
				name: "email anchor changed alongside valid hints",
				mutate: func(obj map[string]any) {
					obj["email"] = "bob@example.com"
					obj["antigravity_capability_hints"] = validHints
				},
				want: credentialMatchIdentityConflict,
			},
			{
				name: "refresh_token changed alongside valid hints without refresh",
				mutate: func(obj map[string]any) {
					obj["refresh_token"] = "ag-rt-other"
					obj["antigravity_capability_hints"] = validHints
				},
				want: credentialMatchRefreshTokenDiverged,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dstObj := baseAntigravityDoc()
				tc.mutate(dstObj)
				got := matchCredentialDocument(srcRaw, mustJSONIndent(t, dstObj), false, true)
				if got.Kind != tc.want {
					t.Fatalf("%s: got %+v, want %v", tc.name, got, tc.want)
				}
			})
		}
	})
}
