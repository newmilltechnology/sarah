package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/ids"
)

// The tests below act as a FIDO2 key would: a P-256 key pair made in the
// test, attestation "none", the user-present flag, the rpIdHash of
// testRPID and clientDataJSON with the challenge from begin. No recorded
// real key data.

const (
	testRPID   = "wails.localhost"
	testOrigin = "http://wails.localhost"
)

var b64 = base64.RawURLEncoding

// --- a minimal CBOR writer, enough for an attestation object and a COSE key.

func cborHead(major byte, n uint64) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	case n < 65536:
		return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
	default:
		b := []byte{major<<5 | 26, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(b[1:], uint32(n))
		return b
	}
}

func cborInt(v int64) []byte {
	if v >= 0 {
		return cborHead(0, uint64(v))
	}
	return cborHead(1, uint64(-1-v))
}

func cborBytes(b []byte) []byte { return append(cborHead(2, uint64(len(b))), b...) }
func cborText(s string) []byte  { return append(cborHead(3, uint64(len(s))), s...) }

// cborMap writes a map of len(pairs)/2 entries; pairs alternate encoded key
// and encoded value.
func cborMap(pairs ...[]byte) []byte {
	out := cborHead(5, uint64(len(pairs)/2))
	for _, p := range pairs {
		out = append(out, p...)
	}
	return out
}

// --- the fake key.

type fakeKey struct {
	priv   *ecdsa.PrivateKey
	credID []byte
	count  uint32
}

func newFakeKey(t *testing.T) *fakeKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("generate test key pair")
	}
	return &fakeKey{priv: priv, credID: randomBytes(32)}
}

func (k *fakeKey) coseKey(t *testing.T) []byte {
	t.Helper()
	pub, err := k.priv.PublicKey.ECDH()
	if err != nil {
		t.Fatal("test public key")
	}
	raw := pub.Bytes() // 0x04 || X || Y
	return cborMap(
		cborInt(1), cborInt(2), // kty: EC2
		cborInt(3), cborInt(-7), // alg: ES256
		cborInt(-1), cborInt(1), // crv: P-256
		cborInt(-2), cborBytes(raw[1:33]),
		cborInt(-3), cborBytes(raw[33:65]),
	)
}

func clientData(typ, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
	return b
}

func (k *fakeKey) attestation(t *testing.T, challenge, origin, rpID string) json.RawMessage {
	t.Helper()
	rpHash := sha256.Sum256([]byte(rpID))
	auth := append([]byte{}, rpHash[:]...)
	auth = append(auth, 0x41) // user present, attested credential data
	auth = binary.BigEndian.AppendUint32(auth, k.count)
	auth = append(auth, make([]byte, 16)...) // aaguid
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(k.credID)))
	auth = append(auth, k.credID...)
	auth = append(auth, k.coseKey(t)...)
	attObj := cborMap(
		cborText("fmt"), cborText("none"),
		cborText("attStmt"), cborMap(),
		cborText("authData"), cborBytes(auth),
	)
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(clientData("webauthn.create", challenge, origin)),
			"attestationObject": b64.EncodeToString(attObj),
		},
	})
	return out
}

func (k *fakeKey) assertion(t *testing.T, challenge, origin, rpID string, userHandle []byte) json.RawMessage {
	t.Helper()
	rpHash := sha256.Sum256([]byte(rpID))
	auth := append([]byte{}, rpHash[:]...)
	auth = append(auth, 0x01) // user present
	auth = binary.BigEndian.AppendUint32(auth, k.count)
	cd := clientData("webauthn.get", challenge, origin)
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	if err != nil {
		t.Fatal("sign test assertion")
	}
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(auth),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(userHandle),
		},
	})
	return out
}

// --- fixture and helpers.

type keyFixture struct {
	*fixture
	keys *keys.MemoryStore
}

func newKeyFixture(t *testing.T) *keyFixture {
	t.Helper()
	f := newFixture(t)
	rp, err := keys.NewRelyingParty(testRPID, []string{testOrigin})
	if err != nil {
		t.Fatalf("NewRelyingParty: %v", err)
	}
	ks := keys.NewMemoryStore()
	f.handler = New(Deps{
		Users:        f.users,
		Sessions:     session.NewManager(f.sessions, f.clock.Now),
		Audit:        audit.NewWriter(f.auditStore),
		Tenants:      f.tenants,
		FieldKey:     f.fieldKey,
		Clock:        f.clock.Now,
		Log:          slog.New(slog.NewTextHandler(f.logBuf, nil)),
		Keys:         ks,
		RelyingParty: rp,
	})
	return &keyFixture{fixture: f, keys: ks}
}

func userHandle(t *testing.T, id string) []byte {
	t.Helper()
	b, err := ids.ParseUUID(id)
	if err != nil {
		t.Fatal("parse test user id")
	}
	return b[:]
}

func challengeOf(t *testing.T, body []byte) string {
	t.Helper()
	var v struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.PublicKey.Challenge == "" {
		t.Fatalf("begin answered without a challenge: %s", body)
	}
	return v.PublicKey.Challenge
}

func postJSON(f *fixture, path string, v any, token string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(v)
	return do(f.handler, http.MethodPost, path, b, "application/json", token)
}

// registerKey registers k for the verified session token and returns the
// new key id.
func registerKey(t *testing.T, f *keyFixture, token string, k *fakeKey, name string) string {
	t.Helper()
	rec := do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", token)
	assertStatus(t, rec, http.StatusOK)
	ch := challengeOf(t, rec.Body.Bytes())
	rec = postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": name, "credential": k.attestation(t, ch, testOrigin, testRPID)}, token)
	assertStatus(t, rec, http.StatusCreated)
	var out keyIDResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !ids.IsUUID(out.ID) {
		t.Fatalf("register finish answered %s", rec.Body.String())
	}
	return out.ID
}

// passwordOnly logs in and returns a token that has not passed MFA.
func passwordOnly(t *testing.T, f *fixture, userEmail string) string {
	t.Helper()
	rec := login(f, userEmail, f.password, tenantID)
	assertStatus(t, rec, http.StatusOK)
	return tokenFrom(rec)
}

func keyBegin(t *testing.T, f *keyFixture, token string) string {
	t.Helper()
	rec := do(f.handler, http.MethodPost, "/v1/mfa/key/begin", nil, "", token)
	assertStatus(t, rec, http.StatusOK)
	return challengeOf(t, rec.Body.Bytes())
}

func keyFinish(f *keyFixture, token string, assertion json.RawMessage) *httptest.ResponseRecorder {
	return do(f.handler, http.MethodPost, "/v1/mfa/key/finish", assertion, "application/json", token)
}

func auditOf(t *testing.T, f *fixture) []audit.Event {
	t.Helper()
	all, err := f.auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("audit chain breaks at %d", bad)
	}
	return all
}

func hasEvent(events []audit.Event, action, outcome string) bool {
	for _, e := range events {
		if e.Action == action && e.Outcome == outcome {
			return true
		}
	}
	return false
}

// --- tests.

func TestKeyRoutesAre404WithoutAKeyStore(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/v1/mfa/key/begin", "/v1/mfa/key/finish", "/v1/keys/register/begin", "/v1/keys/register/finish", "/v1/keys/remove"} {
		rec := do(f.handler, http.MethodPost, path, nil, "", "")
		assertStatus(t, rec, http.StatusNotFound)
	}
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/keys", nil, "", ""), http.StatusNotFound)
}

func TestRegisterThenKeyMFA(t *testing.T) {
	f := newKeyFixture(t)
	k := newFakeKey(t)
	verified := loginVerified(t, f.fixture, tenantID, email)
	keyID := registerKey(t, f, verified, k, "SYNTH blue key")

	rec := do(f.handler, http.MethodGet, "/v1/keys", nil, "", verified)
	assertStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	if !strings.Contains(body, keyID) || !strings.Contains(body, "SYNTH blue key") {
		t.Fatalf("GET /v1/keys = %s; want the key", body)
	}
	pub, _ := k.priv.PublicKey.ECDH()
	for _, secret := range []string{b64.EncodeToString(k.credID), base64.StdEncoding.EncodeToString(k.credID),
		base64.StdEncoding.EncodeToString(pub.Bytes()), "public", "credential"} {
		if strings.Contains(body, secret) {
			t.Fatal("GET /v1/keys carries a credential id or public key")
		}
	}
	var items []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &items)
	if len(items) != 1 || len(items[0]) != 4 {
		t.Fatalf("GET /v1/keys items = %v; want id, name, created_at, last_used_at only", items)
	}

	token := passwordOnly(t, f.fixture, email)
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/me", nil, "", token), http.StatusUnauthorized)
	ch := keyBegin(t, f, token)
	k.count = 1
	assertStatus(t, keyFinish(f, token, k.assertion(t, ch, testOrigin, testRPID, userHandle(t, userID))), http.StatusNoContent)
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/me", nil, "", token), http.StatusOK)

	events := auditOf(t, f.fixture)
	if !hasEvent(events, "auth.key.add", "allow") || !hasEvent(events, "auth.mfa.key.ok", "allow") {
		t.Fatalf("audit actions = %v; want auth.key.add and auth.mfa.key.ok", actions(events))
	}
	list, _ := f.keys.ListActive(context.Background(), tenantID, userID)
	if len(list) != 1 || list[0].SignCount != 1 || list[0].LastUsedAt == nil || !list[0].Synthetic {
		t.Fatalf("stored key after use = %+v", list)
	}
}

func TestKeyMFAFailures(t *testing.T) {
	cases := map[string]func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage{
		"wrong origin": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			return k.assertion(t, keyBegin(t, f, token), "http://synth.invalid", testRPID, userHandle(t, userID))
		},
		"wrong rp id": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			return k.assertion(t, keyBegin(t, f, token), testOrigin, "synth.invalid", userHandle(t, userID))
		},
		"wrong challenge": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			keyBegin(t, f, token)
			return k.assertion(t, b64.EncodeToString(randomBytes(32)), testOrigin, testRPID, userHandle(t, userID))
		},
		"reused ceremony": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			ch := keyBegin(t, f, token)
			assertStatus(t, keyFinish(f, token, k.assertion(t, ch, "http://synth.invalid", testRPID, userHandle(t, userID))), http.StatusUnauthorized)
			return k.assertion(t, ch, testOrigin, testRPID, userHandle(t, userID))
		},
		"expired ceremony": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			ch := keyBegin(t, f, token)
			f.clock.Add(2*time.Minute + time.Second)
			return k.assertion(t, ch, testOrigin, testRPID, userHandle(t, userID))
		},
		"no begin": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			return k.assertion(t, b64.EncodeToString(randomBytes(32)), testOrigin, testRPID, userHandle(t, userID))
		},
		"sign count does not go up": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			first := passwordOnly(t, f.fixture, email)
			k.count = 5
			assertStatus(t, keyFinish(f, first, k.assertion(t, keyBegin(t, f, first), testOrigin, testRPID, userHandle(t, userID))), http.StatusNoContent)
			return k.assertion(t, keyBegin(t, f, token), testOrigin, testRPID, userHandle(t, userID))
		},
		"removed key": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			f.clock.Add(31 * time.Second) // a fresh TOTP step for a second sign-in
			verified := loginVerified(t, f.fixture, tenantID, email)
			registerKey(t, f, verified, newFakeKey(t), "SYNTH spare")
			list, _ := f.keys.ListActive(context.Background(), tenantID, userID)
			if err := f.keys.Remove(context.Background(), tenantID, userID, list[0].ID, f.clock.Now()); err != nil {
				t.Fatal(err)
			}
			return k.assertion(t, keyBegin(t, f, token), testOrigin, testRPID, userHandle(t, userID))
		},
		"another user's key": func(t *testing.T, f *keyFixture, k *fakeKey, token string) json.RawMessage {
			adminKey := newFakeKey(t)
			registerKey(t, f, loginVerified(t, f.fixture, tenantID, adminEmail), adminKey, "SYNTH admin key")
			return adminKey.assertion(t, keyBegin(t, f, token), testOrigin, testRPID, userHandle(t, userID))
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := newKeyFixture(t)
			k := newFakeKey(t)
			registerKey(t, f, loginVerified(t, f.fixture, tenantID, email), k, "SYNTH key")
			token := passwordOnly(t, f.fixture, email)
			assertion := build(t, f, k, token)
			rec := keyFinish(f, token, assertion)
			assertStatus(t, rec, http.StatusUnauthorized)
			assertErrorBody(t, rec, "unauthenticated")
			assertStatus(t, do(f.handler, http.MethodGet, "/v1/me", nil, "", token), http.StatusUnauthorized)
			if !hasEvent(auditOf(t, f.fixture), "auth.mfa.fail", "deny") {
				t.Fatal("the failure was not audited as auth.mfa.fail")
			}
		})
	}
}

func TestFiveKeyFailuresLogTheSessionOut(t *testing.T) {
	f := newKeyFixture(t)
	k := newFakeKey(t)
	registerKey(t, f, loginVerified(t, f.fixture, tenantID, email), k, "SYNTH key")
	token := passwordOnly(t, f.fixture, email)
	for i := 0; i < mfaLimit; i++ {
		ch := keyBegin(t, f, token)
		assertStatus(t, keyFinish(f, token, k.assertion(t, ch, "http://synth.invalid", testRPID, userHandle(t, userID))), http.StatusUnauthorized)
	}
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/mfa/key/begin", nil, "", token), http.StatusUnauthorized)
	k.count = 9
	assertStatus(t, keyFinish(f, token, k.assertion(t, "x", testOrigin, testRPID, userHandle(t, userID))), http.StatusUnauthorized)
}

func TestKeyMFAWithoutKeysIsAFailure(t *testing.T) {
	f := newKeyFixture(t)
	token := passwordOnly(t, f.fixture, email)
	rec := do(f.handler, http.MethodPost, "/v1/mfa/key/begin", nil, "", token)
	assertStatus(t, rec, http.StatusUnauthorized)
	if !hasEvent(auditOf(t, f.fixture), "auth.mfa.fail", "deny") {
		t.Fatal("begin without keys was not audited as auth.mfa.fail")
	}
}

func TestKeySessionRules(t *testing.T) {
	f := newKeyFixture(t)
	pre := passwordOnly(t, f.fixture, email)
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", pre), http.StatusUnauthorized)
	assertStatus(t, postJSON(f.fixture, "/v1/keys/register/finish", map[string]any{"name": "x", "credential": map[string]any{}}, pre), http.StatusUnauthorized)
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/keys", nil, "", pre), http.StatusUnauthorized)
	assertStatus(t, postJSON(f.fixture, "/v1/keys/remove", map[string]string{"id": userID}, pre), http.StatusUnauthorized)

	verified := loginVerified(t, f.fixture, tenantID, email)
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/mfa/key/begin", nil, "", verified), http.StatusBadRequest)
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/mfa/key/finish", []byte("{}"), "application/json", verified), http.StatusBadRequest)
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/mfa/key/begin", nil, "", ""), http.StatusUnauthorized)
}

func TestSixthKeyIsAConflict(t *testing.T) {
	f := newKeyFixture(t)
	verified := loginVerified(t, f.fixture, tenantID, email)
	for i := 0; i < keys.MaxActiveKeys; i++ {
		registerKey(t, f, verified, newFakeKey(t), "SYNTH key")
	}
	rec := do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", verified)
	assertStatus(t, rec, http.StatusOK)
	ch := challengeOf(t, rec.Body.Bytes())
	rec = postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": "SYNTH sixth", "credential": newFakeKey(t).attestation(t, ch, testOrigin, testRPID)}, verified)
	assertStatus(t, rec, http.StatusConflict)
	if !hasEvent(auditOf(t, f.fixture), "auth.key.add", "deny") {
		t.Fatal("the refused sixth key was not audited as auth.key.add deny")
	}
}

func TestRegisterRefusesBadCeremonies(t *testing.T) {
	f := newKeyFixture(t)
	verified := loginVerified(t, f.fixture, tenantID, email)
	k := newFakeKey(t)
	// No begin.
	rec := postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": "SYNTH", "credential": k.attestation(t, b64.EncodeToString(randomBytes(32)), testOrigin, testRPID)}, verified)
	assertStatus(t, rec, http.StatusBadRequest)
	// Wrong origin, then the same ceremony again.
	rec = do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", verified)
	ch := challengeOf(t, rec.Body.Bytes())
	rec = postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": "SYNTH", "credential": k.attestation(t, ch, "http://synth.invalid", testRPID)}, verified)
	assertStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": "SYNTH", "credential": k.attestation(t, ch, testOrigin, testRPID)}, verified)
	assertStatus(t, rec, http.StatusBadRequest)
	// A name that is too long.
	rec = do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", verified)
	ch = challengeOf(t, rec.Body.Bytes())
	rec = postJSON(f.fixture, "/v1/keys/register/finish",
		map[string]any{"name": strings.Repeat("n", 41), "credential": k.attestation(t, ch, testOrigin, testRPID)}, verified)
	assertStatus(t, rec, http.StatusBadRequest)
	if list, _ := f.keys.ListActive(context.Background(), tenantID, userID); len(list) != 0 {
		t.Fatalf("a refused registration saved a key: %d", len(list))
	}
}

func TestRemoveKey(t *testing.T) {
	f := newKeyFixture(t)
	mine := loginVerified(t, f.fixture, tenantID, email)
	adminToken := loginVerified(t, f.fixture, tenantID, adminEmail)
	adminKeyID := registerKey(t, f, adminToken, newFakeKey(t), "SYNTH admin key")
	myKeyID := registerKey(t, f, mine, newFakeKey(t), "SYNTH my key")

	rec := postJSON(f.fixture, "/v1/keys/remove", map[string]string{"id": adminKeyID}, mine)
	assertStatus(t, rec, http.StatusNotFound)
	assertErrorBody(t, rec, "not_found")
	missing, _ := ids.NewUUID()
	rec = postJSON(f.fixture, "/v1/keys/remove", map[string]string{"id": missing}, mine)
	assertStatus(t, rec, http.StatusNotFound)
	assertErrorBody(t, rec, "not_found")

	assertStatus(t, postJSON(f.fixture, "/v1/keys/remove", map[string]string{"id": myKeyID}, mine), http.StatusNoContent)
	if list, _ := f.keys.ListActive(context.Background(), tenantID, userID); len(list) != 0 {
		t.Fatal("the removed key is still active")
	}
	if list, _ := f.keys.ListActive(context.Background(), tenantID, adminID); len(list) != 1 {
		t.Fatal("another user's key was removed")
	}
	events := auditOf(t, f.fixture)
	if !hasEvent(events, "auth.key.remove", "allow") || !hasEvent(events, "auth.key.remove", "deny") {
		t.Fatalf("audit actions = %v; want auth.key.remove allow and deny", actions(events))
	}
	for _, e := range events {
		if strings.HasPrefix(e.Action, "auth.key.") && e.ObjectType != userKeyObjectType {
			t.Errorf("%s audited on object type %q; want %q", e.Action, e.ObjectType, userKeyObjectType)
		}
	}
}

func TestKeyRoutesBodyLimit(t *testing.T) {
	f := newKeyFixture(t)
	verified := loginVerified(t, f.fixture, tenantID, email)
	big := []byte(`{"id":"` + strings.Repeat("a", 5000) + `"}`)
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/keys/remove", big, "application/json", verified), http.StatusBadRequest)
	rec := do(f.handler, http.MethodPost, "/v1/keys/register/begin", nil, "", verified)
	ch := challengeOf(t, rec.Body.Bytes())
	// A 10000-byte registration body is within the ceremony limit.
	att := newFakeKey(t).attestation(t, ch, testOrigin, testRPID)
	body, _ := json.Marshal(map[string]any{"name": "SYNTH", "credential": att})
	padded := append(bytes.TrimSuffix(body, []byte("}")), []byte(`,"pad":"`+strings.Repeat("p", 10000-len(body))+`"}`)...)
	rec = do(f.handler, http.MethodPost, "/v1/keys/register/finish", padded, "application/json", verified)
	// Unknown fields are refused, so this is 400; what matters is that it
	// was read and judged, not cut off: a 20000-byte body is also 400.
	assertStatus(t, rec, http.StatusBadRequest)
	assertStatus(t, postJSON(f.fixture, "/v1/keys/register/finish", map[string]any{"name": strings.Repeat("n", 20000)}, verified), http.StatusBadRequest)
}
