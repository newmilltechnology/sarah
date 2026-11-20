package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Security keys as the second factor (Nicky's decision D5; queue task 674).
// After the password step a session finishes MFA with a TOTP code
// (/v1/mfa/verify) or with a key (/v1/mfa/key/begin and finish). A session
// that has passed MFA may register, list and remove its own user's keys.

const (
	// keyBodyBytes is the body limit of the four ceremony routes; a key's
	// credential is larger than any other request.
	keyBodyBytes = 16384
	// ceremonyTTL is how long a begin's ceremony stays usable.
	ceremonyTTL = 2 * time.Minute

	ceremonyLogin    = "login"
	ceremonyRegister = "register"

	userKeyObjectType = "user_key"
)

// ceremony is one begin's saved state.
type ceremony struct {
	data    webauthn.SessionData
	expires time.Time
}

// ceremonies keeps each begin's state in memory, keyed by session id and
// kind, one per key, single use. In memory, one server process only; move
// to PostgreSQL before a second process (architecture audit R4).
type ceremonies struct {
	mu   sync.Mutex
	byID map[string]ceremony
}

func newCeremonies() *ceremonies { return &ceremonies{byID: make(map[string]ceremony)} }

func (c *ceremonies) put(sessionID, kind string, data webauthn.SessionData, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.byID {
		if !now.Before(v.expires) {
			delete(c.byID, k)
		}
	}
	c.byID[sessionID+"\x00"+kind] = ceremony{data: data, expires: now.Add(ceremonyTTL)}
}

// take removes and returns the live ceremony, if any.
func (c *ceremonies) take(sessionID, kind string, now time.Time) (webauthn.SessionData, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := sessionID + "\x00" + kind
	v, ok := c.byID[key]
	delete(c.byID, key)
	if !ok || !now.Before(v.expires) {
		return webauthn.SessionData{}, false
	}
	return v.data, true
}

// keyRoutes mounts the key routes when both a store and a relying party are
// configured; otherwise those paths fall through to the unknown-route 404.
func (s *server) keyRoutes(mux *http.ServeMux) {
	if s.deps.Keys == nil || s.deps.RelyingParty == nil {
		return
	}
	mux.HandleFunc("POST /v1/mfa/key/begin", s.handleKeyMFABegin)
	mux.HandleFunc("POST /v1/mfa/key/finish", s.handleKeyMFAFinish)
	mux.HandleFunc("POST /v1/keys/register/begin", s.handleKeyRegisterBegin)
	mux.HandleFunc("POST /v1/keys/register/finish", s.handleKeyRegisterFinish)
	mux.HandleFunc("GET /v1/keys", s.handleKeysList)
	mux.HandleFunc("POST /v1/keys/remove", s.handleKeyRemove)
}

// preMFASession returns the session of a caller at the key MFA routes: a
// live session that has passed the password step and not yet MFA.
func (s *server) preMFASession(w http.ResponseWriter, r *http.Request) (string, session.Session, bool) {
	token, ok := bearerToken(r)
	if !ok {
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return "", session.Session{}, false
	}
	sess, err := s.deps.Sessions.Check(r.Context(), token)
	if err != nil {
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return "", session.Session{}, false
	}
	if sess.MFAVerifiedAt != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return "", session.Session{}, false
	}
	return token, sess, true
}

// verifiedSession returns the session and user of a caller who has passed
// MFA and is enabled; anything else is 401.
func (s *server) verifiedSession(w http.ResponseWriter, r *http.Request) (session.Session, users.User, bool) {
	token, ok := bearerToken(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, users.User{}, false
	}
	sess, err := s.deps.Sessions.Check(r.Context(), token)
	if err != nil || sess.MFAVerifiedAt == nil {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, users.User{}, false
	}
	u, err := s.deps.Users.Get(r.Context(), sess.TenantID, sess.UserID)
	if err != nil || u.DisabledAt != nil {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, users.User{}, false
	}
	return sess, u, true
}

// keyUser loads an enabled user and their active keys.
func (s *server) keyUser(ctx context.Context, sess session.Session) (keys.WebAuthnUser, error) {
	u, err := s.deps.Users.Get(ctx, sess.TenantID, sess.UserID)
	if err != nil {
		return keys.WebAuthnUser{}, err
	}
	if u.DisabledAt != nil {
		return keys.WebAuthnUser{}, errors.New("server: user disabled")
	}
	list, err := s.deps.Keys.ListActive(ctx, sess.TenantID, sess.UserID)
	if err != nil {
		return keys.WebAuthnUser{}, err
	}
	return keys.WebAuthnUser{User: u, Keys: list}, nil
}

// readCredential reads a ceremony route's JSON body, at most keyBodyBytes.
func readCredential(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONLimit(w, r, dst, keyBodyBytes)
}

func (s *server) handleKeyMFABegin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token, sess, ok := s.preMFASession(w, r)
	if !ok {
		return
	}
	wu, err := s.keyUser(ctx, sess)
	if err != nil || len(wu.Keys) == 0 {
		s.mfaFailure(w, ctx, token, sess, actorOf(wu))
		return
	}
	assertion, data, err := s.deps.RelyingParty.BeginLogin(wu, webauthn.WithAllowedCredentials(keys.Descriptors(wu.Keys)))
	if err != nil {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	s.ceremony.put(sess.ID, ceremonyLogin, *data, s.now())
	writeJSON(w, http.StatusOK, assertion)
}

func (s *server) handleKeyMFAFinish(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token, sess, ok := s.preMFASession(w, r)
	if !ok {
		return
	}
	// The ceremony is single use: taken now, whatever follows.
	data, live := s.ceremony.take(sess.ID, ceremonyLogin, s.now())
	var raw json.RawMessage
	if !readCredential(w, r, &raw) || !live {
		s.mfaFailure(w, ctx, token, sess, sess.UserID)
		return
	}
	wu, err := s.keyUser(ctx, sess)
	if err != nil || len(wu.Keys) == 0 {
		s.mfaFailure(w, ctx, token, sess, sess.UserID)
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	cred, err := s.deps.RelyingParty.ValidateLogin(wu, data, parsed)
	if err != nil || cred == nil || cred.Authenticator.CloneWarning {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	k, found := keys.FindByCredentialID(wu.Keys, cred.ID)
	if !found {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	if err := s.deps.Keys.MarkUsed(ctx, sess.TenantID, k.ID, cred.Authenticator.SignCount, s.now()); err != nil {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	if err := s.deps.Sessions.VerifyMFA(ctx, token); err != nil {
		s.mfaFailure(w, ctx, token, sess, wu.User.ID)
		return
	}
	if aerr := s.auditEvent(ctx, sess.TenantID, "auth.mfa.key.ok", wu.User.ID, sess.ID, "allow"); aerr != nil {
		_ = s.deps.Sessions.Logout(ctx, token)
		s.logAttr("auth.mfa.key.ok", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	writeNoContent(w)
}

func (s *server) handleKeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess, _, ok := s.verifiedSession(w, r)
	if !ok {
		return
	}
	wu, err := s.keyUser(ctx, sess)
	if err != nil {
		s.logAttr("auth.key.add", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	creation, data, err := s.deps.RelyingParty.BeginRegistration(wu, webauthn.WithExclusions(keys.Descriptors(wu.Keys)))
	if err != nil {
		s.logAttr("auth.key.add", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	s.ceremony.put(sess.ID, ceremonyRegister, *data, s.now())
	writeJSON(w, http.StatusOK, creation)
}

type keyRegisterBody struct {
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

type keyIDResponse struct {
	ID string `json:"id"`
}

func (s *server) handleKeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess, u, ok := s.verifiedSession(w, r)
	if !ok {
		return
	}
	data, live := s.ceremony.take(sess.ID, ceremonyRegister, s.now())
	keyID, err := ids.NewUUID()
	if err != nil {
		s.logAttr("auth.key.add", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	deny := func(status int, code phiguard.Code) {
		if aerr := s.auditKeyEvent(ctx, sess, "auth.key.add", keyID, "deny"); aerr != nil {
			s.logAttr("auth.key.add", "deny", phiguard.ErrInternal)
		}
		s.logAttr("auth.key.add", "deny", code)
		writeError(w, status, code)
	}
	var body keyRegisterBody
	if !readCredential(w, r, &body) || !live || len(body.Credential) == 0 {
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	name, nameOK := keys.NormalizeName(body.Name)
	if !nameOK {
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	wu, err := s.keyUser(ctx, sess)
	if err != nil {
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body.Credential)
	if err != nil {
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	cred, err := s.deps.RelyingParty.CreateCredential(wu, data, parsed)
	if err != nil || cred == nil {
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	k := keys.Key{
		ID:             keyID,
		TenantID:       sess.TenantID,
		UserID:         sess.UserID,
		CredentialID:   cred.ID,
		PublicKey:      cred.PublicKey,
		AAGUID:         cred.Authenticator.AAGUID,
		SignCount:      cred.Authenticator.SignCount,
		BackupEligible: cred.Flags.BackupEligible,
		BackupState:    cred.Flags.BackupState,
		Name:           name,
		CreatedAt:      s.now(),
		Synthetic:      u.Synthetic,
	}
	switch err := s.deps.Keys.Add(ctx, k); {
	case err == nil:
	case errors.Is(err, keys.ErrTooManyKeys), errors.Is(err, keys.ErrDuplicate):
		deny(http.StatusConflict, phiguard.ErrInvalid)
		return
	default:
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if aerr := s.auditKeyEvent(ctx, sess, "auth.key.add", keyID, "allow"); aerr != nil {
		// The key is saved; the missing record is logged and repaired out
		// of band, as the switches routes do.
		s.logAttr("auth.key.add", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	writeJSON(w, http.StatusCreated, keyIDResponse{ID: keyID})
}

type keyListItem struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (s *server) handleKeysList(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := s.verifiedSession(w, r)
	if !ok {
		return
	}
	list, err := s.deps.Keys.ListActive(r.Context(), sess.TenantID, sess.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]keyListItem, 0, len(list))
	for _, k := range list {
		out = append(out, keyListItem{ID: k.ID, Name: k.Name, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

type keyRemoveBody struct {
	ID string `json:"id"`
}

func (s *server) handleKeyRemove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess, _, ok := s.verifiedSession(w, r)
	if !ok {
		return
	}
	var body keyRemoveBody
	if !decodeJSON(w, r, &body) || !ids.IsUUID(body.ID) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	switch err := s.deps.Keys.Remove(ctx, sess.TenantID, sess.UserID, body.ID, s.now()); {
	case err == nil:
	case errors.Is(err, keys.ErrNotFound):
		if aerr := s.auditKeyEvent(ctx, sess, "auth.key.remove", body.ID, "deny"); aerr != nil {
			s.logAttr("auth.key.remove", "deny", phiguard.ErrInternal)
		}
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	default:
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if aerr := s.auditKeyEvent(ctx, sess, "auth.key.remove", body.ID, "allow"); aerr != nil {
		s.logAttr("auth.key.remove", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	writeNoContent(w)
}

// auditKeyEvent records an action on one of the caller's keys.
func (s *server) auditKeyEvent(ctx context.Context, sess session.Session, action, keyID, outcome string) error {
	return s.deps.Audit.Record(ctx, audit.Event{
		TenantID:    sess.TenantID,
		ActorUserID: sess.UserID,
		Action:      action,
		ObjectType:  userKeyObjectType,
		ObjectID:    keyID,
		Outcome:     outcome,
		Source:      "server",
	})
}

// actorOf is the user id for an audit record, or "" when none was loaded.
func actorOf(wu keys.WebAuthnUser) string { return wu.User.ID }
