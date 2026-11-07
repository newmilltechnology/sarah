package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/phiguard"
)

const (
	maxBodyBytes = 4096
	loginWindow  = 15 * time.Minute
	loginLimit   = 5
	mfaLimit     = 5
)

type Deps struct {
	Users    users.Store
	Sessions *session.Manager
	Audit    *audit.Writer
	FieldKey []byte
	Clock    func() time.Time
	Log      *slog.Logger
}

type server struct {
	deps      Deps
	dummyHash string
	limiter   *loginLimiter
	counters  *counterStore
	attempts  *attemptStore
}

func New(d Deps) http.Handler {
	s := &server{
		deps:      d,
		dummyHash: dummyPasswordHash(),
		limiter:   newLoginLimiter(),
		counters:  newCounterStore(),
		attempts:  newAttemptStore(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/login", s.handleLogin)
	mux.HandleFunc("POST /v1/mfa/verify", s.handleMFAVerify)
	mux.HandleFunc("POST /v1/logout", s.handleLogout)
	mux.HandleFunc("GET /v1/me", s.handleMe)
	mux.HandleFunc("/", s.handleNotFound)
	return mux
}

func dummyPasswordHash() string {
	h, err := password.Hash("synth-dummy-not-a-real-password")
	if err != nil {
		panic("server: cannot build dummy password hash")
	}
	return h
}

type loginBody struct {
	TenantID string `json:"tenant_id"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginResponse struct {
	Token       string `json:"token"`
	MFARequired bool   `json:"mfa_required"`
}

type mfaBody struct {
	Code string `json:"code"`
}

type meResponse struct {
	UserID      string `json:"user_id"`
	TenantID    string `json:"tenant_id"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body loginBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}

	email := users.NormalizeEmail(body.Email)
	key := body.TenantID + "\x00" + email
	now := s.now()

	if s.limiter.limited(key, now) {
		if isCanonicalTenantID(body.TenantID) {
			if err := s.auditEvent(r.Context(), body.TenantID, "auth.login.limited", "", "", "deny"); err != nil {
				s.logAttr("auth.login.limited", "deny", phiguard.ErrInternal)
			}
		}
		s.logAttr("auth.login.limited", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	u, err := s.deps.Users.FindByEmail(r.Context(), body.TenantID, body.Email)
	hash := s.dummyHash
	actor := ""
	if err == nil {
		hash = u.PasswordHash
		actor = u.ID
	}

	ok, _ := password.Verify(body.Password, hash)
	valid := err == nil && ok && u.DisabledAt == nil && u.MFAEnabled && len(u.TOTPSecretEnc) > 0
	if !valid {
		s.limiter.fail(key, now)
		if isCanonicalTenantID(body.TenantID) {
			if aerr := s.auditEvent(r.Context(), body.TenantID, "auth.login.fail", actor, "", "deny"); aerr != nil {
				s.logAttr("auth.login.fail", "deny", phiguard.ErrInternal)
			}
		}
		s.logAttr("auth.login.fail", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	token, err := s.deps.Sessions.Start(r.Context(), u.TenantID, u.ID)
	if err != nil {
		s.logAttr("auth.login.ok", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	s.limiter.clear(key)

	if aerr := s.auditEvent(r.Context(), u.TenantID, "auth.login.ok", u.ID, session.HashToken(token), "allow"); aerr != nil {
		_ = s.deps.Sessions.Logout(r.Context(), token)
		s.logAttr("auth.login.ok", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	writeJSON(w, http.StatusOK, loginResponse{Token: token, MFARequired: true})
}

func (s *server) handleMFAVerify(w http.ResponseWriter, r *http.Request) {
	token, ok := bearerToken(r)
	if !ok {
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	sess, err := s.deps.Sessions.Check(r.Context(), token)
	if err != nil {
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	if sess.MFAVerifiedAt != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}

	var body mfaBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}

	u, err := s.deps.Users.Get(r.Context(), sess.TenantID, sess.UserID)
	if err != nil || u.DisabledAt != nil || !u.MFAEnabled || len(u.TOTPSecretEnc) == 0 {
		s.mfaFailure(r.Context(), token, sess, "", "deny")
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	secret, err := fieldcrypt.Open(s.deps.FieldKey, u.TOTPSecretEnc, fieldcrypt.TOTPSecretAAD(sess.TenantID, sess.UserID))
	if err != nil {
		s.mfaFailure(r.Context(), token, sess, u.ID, "deny")
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	defer zeroBytes(secret)

	matched, err := totp.Validate(secret, body.Code, s.now(), 6, totp.SHA1)
	zeroBytes(secret)
	if err != nil || !s.counters.accept(counterKey(sess.TenantID, sess.UserID), matched) {
		s.mfaFailure(r.Context(), token, sess, u.ID, "deny")
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	if err := s.deps.Sessions.VerifyMFA(r.Context(), token); err != nil {
		s.mfaFailure(r.Context(), token, sess, u.ID, "deny")
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	s.attempts.clear(sess.ID)

	if aerr := s.auditEvent(r.Context(), sess.TenantID, "auth.mfa.ok", u.ID, sess.ID, "allow"); aerr != nil {
		_ = s.deps.Sessions.Logout(r.Context(), token)
		s.logAttr("auth.mfa.ok", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	writeNoContent(w)
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token, ok := bearerToken(r)
	if !ok {
		s.logAttr("auth.logout", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	if _, err := session.ParseToken(token); err != nil {
		s.logAttr("auth.logout", "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	sess, err := s.deps.Sessions.Check(r.Context(), token)
	if err != nil {
		_ = s.deps.Sessions.Logout(r.Context(), token)
		writeNoContent(w)
		return
	}

	if err := s.deps.Sessions.Logout(r.Context(), token); err != nil {
		s.logAttr("auth.logout", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	s.attempts.clear(sess.ID)

	if aerr := s.auditEvent(r.Context(), sess.TenantID, "auth.logout", sess.UserID, sess.ID, "allow"); aerr != nil {
		s.logAttr("auth.logout", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	writeNoContent(w)
}

func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	token, ok := bearerToken(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	sess, err := s.deps.Sessions.Check(r.Context(), token)
	if err != nil || sess.MFAVerifiedAt == nil {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	u, err := s.deps.Users.Get(r.Context(), sess.TenantID, sess.UserID)
	if err != nil || u.DisabledAt != nil {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}

	writeJSON(w, http.StatusOK, meResponse{
		UserID:      u.ID,
		TenantID:    u.TenantID,
		Role:        string(u.Role),
		DisplayName: u.DisplayName,
	})
}

func (s *server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
}

func (s *server) mfaFailure(ctx context.Context, token string, sess session.Session, actor string, outcome string) {
	n := s.attempts.increment(sess.ID)
	if n >= mfaLimit {
		_ = s.deps.Sessions.Logout(ctx, token)
		s.attempts.clear(sess.ID)
	}
	if err := s.auditEvent(ctx, sess.TenantID, "auth.mfa.fail", actor, sess.ID, outcome); err != nil {
		s.logAttr("auth.mfa.fail", outcome, phiguard.ErrInternal)
	}
	s.logAttr("auth.mfa.fail", outcome, phiguard.ErrUnauthenticated)
}

func (s *server) auditEvent(ctx context.Context, tenantID, action, actorUserID, sessionID, outcome string) error {
	return s.deps.Audit.Record(ctx, audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      action,
		ObjectType:  "session",
		ObjectID:    sessionID,
		Outcome:     outcome,
		Source:      "server",
	})
}

func (s *server) logAttr(action, outcome string, code phiguard.Code) {
	if s.deps.Log == nil {
		return
	}
	s.deps.Log.Info("auth event", "action", action, "outcome", outcome, "code", string(code))
}

func (s *server) now() time.Time {
	if s.deps.Clock == nil {
		return time.Now()
	}
	return s.deps.Clock()
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if strings.TrimSpace(r.Header.Get("Content-Type")) != "application/json" {
		return false
	}
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return false
	}
	return true
}

func bearerToken(r *http.Request) (string, bool) {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(raw[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code phiguard.Code) {
	writeJSON(w, status, map[string]string{"error": string(code)})
}

func writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func isCanonicalTenantID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return false
		}
	}
	return true
}

func counterKey(tenantID, userID string) string {
	return tenantID + "\x00" + userID
}

type loginEntry struct {
	first    time.Time
	failures int
}

type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]loginEntry
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{entries: make(map[string]loginEntry)}
}

func (l *loginLimiter) limited(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(now)
	e, ok := l.entries[key]
	return ok && e.failures >= loginLimit
}

func (l *loginLimiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(now)
	e, ok := l.entries[key]
	if !ok {
		l.entries[key] = loginEntry{first: now, failures: 1}
		return
	}
	e.failures++
	l.entries[key] = e
}

func (l *loginLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *loginLimiter) sweep(now time.Time) {
	for key, e := range l.entries {
		if now.Sub(e.first) >= loginWindow {
			delete(l.entries, key)
		}
	}
}

type counterStore struct {
	mu   sync.Mutex
	last map[string]int64
}

func newCounterStore() *counterStore {
	return &counterStore{last: make(map[string]int64)}
}

func (c *counterStore) accept(key string, matched int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if matched <= c.last[key] {
		return false
	}
	c.last[key] = matched
	return true
}

type attemptStore struct {
	mu       sync.Mutex
	attempts map[string]int
}

func newAttemptStore() *attemptStore {
	return &attemptStore{attempts: make(map[string]int)}
}

func (a *attemptStore) increment(sessionID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts[sessionID]++
	return a.attempts[sessionID]
}

func (a *attemptStore) clear(sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.attempts, sessionID)
}
