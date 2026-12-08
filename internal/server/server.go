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
	"newmill-platform/internal/authz"
	"newmill-platform/internal/backup"
	"newmill-platform/internal/build"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenants"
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
	Tenants  tenants.Store
	FieldKey []byte
	Clock    func() time.Time
	Log      *slog.Logger

	// Keys and RelyingParty serve the security-key routes (keys.go). When
	// either is nil those routes answer 404, as unknown routes do.
	Keys         keys.Store
	RelyingParty *keys.RelyingParty

	// Data holds the services behind the data routes (data.go); a nil
	// service leaves its routes unmounted.
	Data DataDeps
	// Relay moves pending care-team audit records into the chain (task
	// 673). It runs after each care-team change and view; a record it
	// cannot move stays pending and is retried on the next.
	Relay *audit.Relay
	// Backup runs and reports the encrypted copies (backup.go); nil leaves
	// the backup routes unmounted.
	Backup *backup.Manager
	// LockedSettings are the security switches a shipped clinic build has
	// locked ("all" locks every one); the Settings page shows them read-only
	// and the server refuses a change (Nicky, 2026-11-20: the core keeps
	// every setting; a clinic build locks them).
	LockedSettings []string
	// Settings holds the settings modules declare (internal/settings);
	// nil leaves /v1/admin/settings unmounted.
	Settings *settings.Settings
	// Build is the product this server is (NEWMILL_BUILD); the zero value is
	// the clinic product. It decides which roles an admin may give.
	Build build.Profile
	// CustomerWords reads the build's customer words (the customers
	// module's registry: one, many, former, inactive) for /v1/me; set by
	// serverwire when the customers module is in the build, so this
	// package keeps no module import. nil leaves "words" an empty object.
	CustomerWords func(ctx context.Context, tenantID string) map[string]string
	// CustomerWrite reports whether a role may create customers and edit
	// their contact details (the customers registry's grants), for the
	// customer_write of /v1/me; nil answers false.
	CustomerWrite func(role authz.Role) bool
	// DataDir is the server's data folder (NEWMILL_DATA_DIR); empty when unset.
	// Modules keep local files under it, such as the dev outbox.
	DataDir string
}

type server struct {
	deps      Deps
	dummyHash string
	limiter   *loginLimiter
	ceremony  *ceremonies
	enroll    *enrollTickets
}

func New(d Deps) http.Handler {
	s := &server{
		deps:      d,
		dummyHash: dummyPasswordHash(),
		limiter:   newLoginLimiter(),
		ceremony:  newCeremonies(),
		enroll:    newEnrollTickets(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/login", s.handleLogin)
	mux.HandleFunc("POST /v1/mfa/verify", s.handleMFAVerify)
	mux.HandleFunc("POST /v1/logout", s.handleLogout)
	mux.HandleFunc("GET /v1/me", s.handleMe)
	mux.HandleFunc("GET /v1/admin/switches", s.handleSwitchesGet)
	mux.HandleFunc("POST /v1/admin/switches", s.handleSwitchesPost)
	s.keyRoutes(mux)
	s.dataRoutes(mux)
	s.uploadRoutes(mux)
	s.backupRoutes(mux)
	s.staffRoutes(mux)
	s.moduleSettingsRoutes(mux)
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
	Build       string `json:"build"`
	// Words is what the build calls its customers (one, many, former,
	// inactive) from the customers module's registry; an empty object
	// when the build has no customers module.
	Words map[string]string `json:"words"`
	// CustomerWrite is whether the role may create customers and edit
	// their contact details; the window offers New and Save on it.
	CustomerWrite bool `json:"customer_write"`
}

type switchesResponse struct {
	HIPAACovered bool         `json:"hipaa_covered"`
	Switches     switches.Set `json:"switches"`
	// Locked lists the switches this install has locked (ship-time
	// setting); they show but cannot be changed.
	Locked []string `json:"locked"`
}

type switchBody struct {
	Switch string `json:"switch"`
	Level  string `json:"level"`
}

// The only two levels a request may ask for.
const (
	levelFull  = "full"
	levelLower = "lower"
)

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
	// A clinic that has turned the second step off (its mfa switch lowered;
	// never possible for a HIPAA-covered clinic) signs in on the password.
	lowered := isCanonicalTenantID(body.TenantID) && s.mfaLowered(r.Context(), body.TenantID)
	valid := err == nil && ok && u.DisabledAt == nil && (lowered || (u.MFAEnabled && len(u.TOTPSecretEnc) > 0))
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

	if lowered {
		if err := s.deps.Sessions.VerifyMFA(r.Context(), token); err != nil {
			_ = s.deps.Sessions.Logout(r.Context(), token)
			writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
			return
		}
		if aerr := s.auditEvent(r.Context(), u.TenantID, "auth.mfa.skipped", u.ID, session.HashToken(token), "allow"); aerr != nil {
			_ = s.deps.Sessions.Logout(r.Context(), token)
			writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
			return
		}
		writeJSON(w, http.StatusOK, loginResponse{Token: token, MFARequired: false})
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
		s.mfaFailure(w, r.Context(), token, sess, "")
		return
	}

	secret, err := fieldcrypt.Open(s.deps.FieldKey, u.TOTPSecretEnc, fieldcrypt.TOTPSecretAAD(sess.TenantID, sess.UserID))
	if err != nil {
		s.mfaFailure(w, r.Context(), token, sess, u.ID)
		return
	}
	defer zeroBytes(secret)

	matched, err := totp.Validate(secret, body.Code, s.now(), 6, totp.SHA1)
	zeroBytes(secret)
	if err != nil {
		s.mfaFailure(w, r.Context(), token, sess, u.ID)
		return
	}

	advanced, err := s.deps.Users.AdvanceTOTPStep(r.Context(), sess.TenantID, sess.UserID, matched)
	if err != nil {
		_ = s.deps.Sessions.Logout(r.Context(), token)
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if !advanced {
		s.mfaFailure(w, r.Context(), token, sess, u.ID)
		return
	}

	if err := s.deps.Sessions.VerifyMFA(r.Context(), token); err != nil {
		s.mfaFailure(w, r.Context(), token, sess, u.ID)
		return
	}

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
		UserID:        u.ID,
		TenantID:      u.TenantID,
		Role:          string(u.Role),
		DisplayName:   u.DisplayName,
		Build:         s.deps.Build.Name(),
		Words:         s.customerWords(r.Context(), u.TenantID),
		CustomerWrite: s.deps.CustomerWrite != nil && s.deps.CustomerWrite(u.Role),
	})
}

// customerWords is the "words" of /v1/me: the customers registry's when
// the build carries the customers module (the func is set), and always a
// non-nil map, so the answer carries an empty object when it does not.
func (s *server) customerWords(ctx context.Context, tenantID string) map[string]string {
	if s.deps.CustomerWords == nil {
		return map[string]string{}
	}
	w := s.deps.CustomerWords(ctx, tenantID)
	if w == nil {
		return map[string]string{}
	}
	return w
}

// adminSwitchesForbiddenAction is audited with outcome deny when a caller who
// is not an enabled admin of the session's clinic reaches the switches routes.
const adminSwitchesForbiddenAction = "admin.switches.forbidden"

// switchesLogAction is the log line for a request at the switches routes that
// is refused before any decision: a session, level or store fault.
const switchesLogAction = "admin.switches"

// parseLevel turns the level of a request body into a switches.Level. Only
// "full" and "lower" are accepted; anything else is an invalid request.
func parseLevel(s string) (switches.Level, bool) {
	switch s {
	case levelFull:
		return switches.Full, true
	case levelLower:
		return switches.Lower, true
	default:
		return switches.Full, false
	}
}

// adminSession returns the session of a caller allowed at the switches
// routes: a session that has passed MFA whose user is an enabled admin of the
// clinic that session belongs to. A missing, bad, unverified or
// user-less session is 401 unauthenticated. An authenticated caller who is
// not an admin is 403 forbidden, audited as admin.switches.forbidden with
// outcome deny: the refusal is the point of that audit, so an audit write that
// fails there is logged and does not change the answer.
func (s *server) adminSession(w http.ResponseWriter, r *http.Request) (session.Session, bool) {
	ctx := r.Context()

	token, ok := bearerToken(r)
	if !ok {
		s.logAttr(switchesLogAction, "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, false
	}

	sess, err := s.deps.Sessions.Check(ctx, token)
	if err != nil || sess.MFAVerifiedAt == nil {
		s.logAttr(switchesLogAction, "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, false
	}

	u, err := s.deps.Users.Get(ctx, sess.TenantID, sess.UserID)
	if err != nil || u.DisabledAt != nil {
		s.logAttr(switchesLogAction, "deny", phiguard.ErrUnauthenticated)
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return session.Session{}, false
	}

	if u.Role != authz.RoleAdmin {
		if aerr := s.auditTenantEvent(ctx, sess, adminSwitchesForbiddenAction, "deny"); aerr != nil {
			s.logAttr(adminSwitchesForbiddenAction, "deny", phiguard.ErrInternal)
		}
		s.logAttr(adminSwitchesForbiddenAction, "deny", phiguard.ErrForbidden)
		writeError(w, http.StatusForbidden, phiguard.ErrForbidden)
		return session.Session{}, false
	}

	return sess, true
}

// handleSwitchesGet answers with the session's own clinic: its HIPAA flag and
// its seven switches. A clinic never sees another clinic's switches.
func (s *server) handleSwitchesGet(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}

	t, err := s.deps.Tenants.Get(r.Context(), sess.TenantID)
	if err != nil {
		s.logAttr("admin.switches.read", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	writeJSON(w, http.StatusOK, switchesResponse{
		HIPAACovered: t.HIPAACovered,
		Switches:     t.Switches,
		Locked:       s.lockedList(),
	})
}

// handleSwitchesPost moves one of the session's own clinic's switches,
// decided by switches.Change. A refused decision is audited and nothing is
// saved. An allowed decision is saved first, then audited with outcome allow.
func (s *server) handleSwitchesPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}

	var body switchBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}

	level, ok := parseLevel(body.Level)
	if !ok {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if s.locked(body.Switch) {
		if aerr := s.auditTenantEvent(ctx, sess, "admin.switches.locked", "deny"); aerr != nil {
			s.logAttr("admin.switches.locked", "deny", phiguard.ErrInternal)
		}
		writeError(w, http.StatusForbidden, phiguard.ErrForbidden)
		return
	}

	t, err := s.deps.Tenants.Get(ctx, sess.TenantID)
	if err != nil {
		s.logAttr("admin.switches.write", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	updated, decision := switches.Change(t, body.Switch, level)
	if !decision.Allowed {
		// Nothing is saved. The refusal is audited before the answer, and a
		// refusal the server cannot record is answered 500: a denial that
		// leaves no audit trail is not a denial this platform reports as
		// made.
		if aerr := s.auditTenantEvent(ctx, sess, decision.AuditAction, "deny"); aerr != nil {
			s.logAttr("admin.switches.write", "deny", phiguard.ErrInternal)
			writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
			return
		}
		s.logAttr(decision.AuditAction, "deny", phiguard.ErrForbidden)
		writeError(w, http.StatusForbidden, phiguard.ErrForbidden)
		return
	}

	if err := s.deps.Tenants.SaveSwitches(ctx, sess.TenantID, updated.Switches); err != nil {
		s.logAttr("admin.switches.write", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	// The switch change is saved and stays saved. If this audit write fails
	// the answer is 500 and the change is NOT rolled back: a security setting
	// has moved, and rolling it back here would hide that from the clinic and
	// undo an allowed decision on a storage fault. The failed write is logged
	// and the audit trail is repaired out of band.
	if aerr := s.auditTenantEvent(ctx, sess, decision.AuditAction, "allow"); aerr != nil {
		s.logAttr("admin.switches.write", "allow", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}

	writeJSON(w, http.StatusOK, switchesResponse{
		HIPAACovered: updated.HIPAACovered,
		Switches:     updated.Switches,
		Locked:       s.lockedList(),
	})
}

func (s *server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
}

func (s *server) mfaFailure(w http.ResponseWriter, ctx context.Context, token string, sess session.Session, actor string) {
	n, err := s.deps.Sessions.AddMFAFailure(ctx, token)
	if err != nil {
		_ = s.deps.Sessions.Logout(ctx, token)
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if n >= mfaLimit {
		_ = s.deps.Sessions.Logout(ctx, token)
	}
	if aerr := s.auditEvent(ctx, sess.TenantID, "auth.mfa.fail", actor, sess.ID, "deny"); aerr != nil {
		s.logAttr("auth.mfa.fail", "deny", phiguard.ErrInternal)
	}
	s.logAttr("auth.mfa.fail", "deny", phiguard.ErrUnauthenticated)
	writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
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

// auditTenantEvent records one action of the switches routes: the actor and
// the object are the caller's own clinic.
func (s *server) auditTenantEvent(ctx context.Context, sess session.Session, action, outcome string) error {
	return s.deps.Audit.Record(ctx, audit.Event{
		TenantID:    sess.TenantID,
		ActorUserID: sess.UserID,
		Action:      action,
		ObjectType:  "tenant",
		ObjectID:    sess.TenantID,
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
	return decodeJSONLimit(w, r, dst, maxBodyBytes)
}

// decodeJSONLimit is decodeJSON with a body limit of its own.
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if strings.TrimSpace(r.Header.Get("Content-Type")) != "application/json" {
		return false
	}
	body := http.MaxBytesReader(w, r.Body, limit)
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

type loginEntry struct {
	first    time.Time
	failures int
}

// in memory, one server process only; move to PostgreSQL before a second process (architecture audit R4)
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
