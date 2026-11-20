package server

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Staff sign-up and staff management (Nicky, 2026-11-20).
//
// An admin adds a staff member and is shown a one-time setup code once. The
// staff member, on the sign-in page, enters the clinic, their email and the
// code (/v1/enroll/start); the server makes them a fresh authenticator
// secret, shown as a QR code and as text; they confirm it with one code and
// choose their own password (/v1/enroll/finish). Then they sign in as anyone
// does. An admin can also disable and enable staff, reset a lost phone or
// key (which removes the second factor and every key, ends their sessions,
// and gives a new setup code), and issue a new setup code. Every action is
// audited (object type "user"). Mounted only when the user store supports
// users.Admin.

const (
	userObjectType = "user"
	enrollTTL      = 15 * time.Minute
	totpIssuer     = "Bedstone"
	maxPassword    = 128
)

// enrollTicket is one started enrollment, in memory: the new secret waits
// here until it is confirmed.
type enrollTicket struct {
	tenantID, userID, email string
	codeHash                []byte
	secret                  []byte
	expires                 time.Time
}

type enrollTickets struct {
	mu   sync.Mutex
	byID map[string]enrollTicket
}

func newEnrollTickets() *enrollTickets { return &enrollTickets{byID: map[string]enrollTicket{}} }

func (e *enrollTickets) put(t enrollTicket, now time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, v := range e.byID {
		if !now.Before(v.expires) {
			delete(e.byID, k)
		}
	}
	e.byID[id] = t
	return id, nil
}

// take removes and returns a live ticket.
func (e *enrollTickets) take(id string, now time.Time) (enrollTicket, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.byID[id]
	delete(e.byID, id)
	if !ok || !now.Before(t.expires) {
		return enrollTicket{}, false
	}
	return t, true
}

func (s *server) staffRoutes(mux *http.ServeMux) {
	if _, ok := s.deps.Users.(users.Admin); !ok {
		return
	}
	if _, ok := s.deps.Users.(users.Lister); !ok {
		return
	}
	mux.HandleFunc("POST /v1/enroll/start", s.handleEnrollStart)
	mux.HandleFunc("POST /v1/enroll/finish", s.handleEnrollFinish)
	mux.HandleFunc("GET /v1/admin/staff", s.handleStaffList)
	mux.HandleFunc("POST /v1/admin/staff", s.handleStaffAdd)
	mux.HandleFunc("POST /v1/admin/staff/{id}/{action}", s.handleStaffAction)
}

func (s *server) admin() users.Admin { return s.deps.Users.(users.Admin) }

func (s *server) auditUser(ctx context.Context, tenantID, actor, action, userID, outcome string) error {
	return s.deps.Audit.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actor, Action: action,
		ObjectType: userObjectType, ObjectID: userID, Outcome: outcome, Source: "server",
	})
}

// newInvite saves a fresh setup code for userID and returns it, to show
// once.
func (s *server) newInvite(ctx context.Context, tenantID, userID, by string) (string, time.Time, error) {
	code, err := users.NewSetupCode()
	if err != nil {
		return "", time.Time{}, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	exp := now.Add(users.InviteTTL)
	if err := s.admin().AddInvite(ctx, users.Invite{ID: id, TenantID: tenantID, UserID: userID,
		CodeHash: users.HashSetupCode(tenantID, userID, code), CreatedBy: by, CreatedAt: now, ExpiresAt: exp}); err != nil {
		return "", time.Time{}, err
	}
	return code, exp, nil
}

// --- enrollment (no session yet).

type enrollStartBody struct {
	TenantID  string `json:"tenant_id"`
	Email     string `json:"email"`
	SetupCode string `json:"setup_code"`
}

type enrollStartReply struct {
	Ticket     string `json:"ticket"`
	OTPAuthURI string `json:"otpauth_uri"`
	Secret     string `json:"secret"`
}

func (s *server) handleEnrollStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body enrollStartBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	email := users.NormalizeEmail(body.Email)
	key := "enroll\x00" + body.TenantID + "\x00" + email
	now := s.now()
	refuse := func(actor string) {
		s.limiter.fail(key, now)
		if isCanonicalTenantID(body.TenantID) {
			if aerr := s.auditUser(ctx, body.TenantID, actor, "auth.enroll.start", actor, "deny"); aerr != nil {
				s.logAttr("auth.enroll.start", "deny", phiguard.ErrInternal)
			}
		}
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
	}
	if s.limiter.limited(key, now) {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	u, err := s.deps.Users.FindByEmail(ctx, body.TenantID, body.Email)
	if err != nil || u.DisabledAt != nil || u.MFAEnabled {
		refuse(u.ID)
		return
	}
	hash := users.HashSetupCode(u.TenantID, u.ID, body.SetupCode)
	ok, err := s.admin().CheckInvite(ctx, u.TenantID, u.ID, hash, now)
	if err != nil || !ok {
		refuse(u.ID)
		return
	}
	secret, err := totp.NewSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	ticket, err := s.enroll.put(enrollTicket{tenantID: u.TenantID, userID: u.ID, email: u.Email, codeHash: hash,
		secret: secret, expires: now.Add(enrollTTL)}, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	s.limiter.clear(key)
	if aerr := s.auditUser(ctx, u.TenantID, u.ID, "auth.enroll.start", u.ID, "allow"); aerr != nil {
		s.logAttr("auth.enroll.start", "allow", phiguard.ErrInternal)
	}
	b32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	writeJSON(w, http.StatusOK, enrollStartReply{Ticket: ticket, Secret: b32, OTPAuthURI: otpauthURI(u.Email, b32)})
}

// otpauthURI is the standard authenticator link a QR code carries.
func otpauthURI(email, b32 string) string {
	label := url.PathEscape(totpIssuer + ":" + email)
	q := url.Values{}
	q.Set("secret", b32)
	q.Set("issuer", totpIssuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

type enrollFinishBody struct {
	Ticket   string `json:"ticket"`
	Code     string `json:"code"`
	Password string `json:"password"`
}

// ErrWeakPassword-style answers carry the invalid code only.
func passwordOK(pw string) bool {
	n := utf8.RuneCountInString(pw)
	return utf8.ValidString(pw) && n >= users.MinPasswordRunes && len(pw) <= maxPassword && strings.TrimSpace(pw) != ""
}

func (s *server) handleEnrollFinish(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var body enrollFinishBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	now := s.now()
	t, ok := s.enroll.take(body.Ticket, now)
	if !ok {
		writeError(w, http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	deny := func(status int, code phiguard.Code) {
		if aerr := s.auditUser(ctx, t.tenantID, t.userID, "auth.enroll.finish", t.userID, "deny"); aerr != nil {
			s.logAttr("auth.enroll.finish", "deny", phiguard.ErrInternal)
		}
		writeError(w, status, code)
	}
	if !passwordOK(body.Password) {
		// The ticket stays usable for another try with a better password.
		_, _ = s.enroll.put(t, now)
		deny(http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	step, err := totp.Validate(t.secret, strings.TrimSpace(body.Code), now, 6, totp.SHA1)
	if err != nil {
		deny(http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	hash, err := password.Hash(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	sealed, err := fieldcrypt.Seal(s.deps.FieldKey, t.secret, fieldcrypt.TOTPSecretAAD(t.tenantID, t.userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if err := s.admin().UseInvite(ctx, t.tenantID, t.userID, t.codeHash, now); err != nil {
		deny(http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	if err := s.admin().CompleteEnrollment(ctx, t.tenantID, t.userID, hash, sealed); err != nil {
		deny(http.StatusUnauthorized, phiguard.ErrUnauthenticated)
		return
	}
	// The confirming code may not be used again to sign in.
	_, _ = s.deps.Users.AdvanceTOTPStep(ctx, t.tenantID, t.userID, step)
	if aerr := s.auditUser(ctx, t.tenantID, t.userID, "auth.enroll.finish", t.userID, "allow"); aerr != nil {
		s.logAttr("auth.enroll.finish", "allow", phiguard.ErrInternal)
	}
	writeNoContent(w)
}

// --- admin staff management.

type staffAdminItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Status      string `json:"status"` // active, setup_pending, needs_new_code, disabled
	Keys        int    `json:"keys"`
}

func (s *server) handleStaffList(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	list, err := s.deps.Users.(users.Lister).ListByTenant(ctx, sess.TenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]staffAdminItem, 0, len(list))
	for _, u := range list {
		item := staffAdminItem{ID: u.ID, DisplayName: u.DisplayName, Email: u.Email, Role: string(u.Role), Status: "active"}
		switch {
		case u.DisabledAt != nil:
			item.Status = "disabled"
		case !u.MFAEnabled:
			item.Status = "needs_new_code"
			if open, _ := s.admin().OpenInvite(ctx, u.TenantID, u.ID, s.now()); open {
				item.Status = "setup_pending"
			}
		}
		if s.deps.Keys != nil {
			if keys, err := s.deps.Keys.ListActive(ctx, u.TenantID, u.ID); err == nil {
				item.Keys = len(keys)
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}

type staffAddBody struct {
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
}

type setupCodeReply struct {
	ID        string    `json:"id"`
	SetupCode string    `json:"setup_code"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *server) handleStaffAdd(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var body staffAddBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	role := authz.Role(body.Role)
	switch role {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk:
	default:
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	name := strings.TrimSpace(body.DisplayName)
	email := users.NormalizeEmail(body.Email)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.Count(email, "@") != 1 || len(email) > 254 {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := ids.NewUUID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	// No one knows this password: the staff member sets their own at
	// enrollment, and until then MFA is off, so sign-in is refused.
	unusable := make([]byte, 32)
	if _, err := rand.Read(unusable); err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	hash, err := password.Hash(hex.EncodeToString(unusable))
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	err = s.deps.Users.Create(ctx, users.User{ID: id, TenantID: sess.TenantID, Email: email, DisplayName: name, Role: role,
		PasswordHash: hash, Synthetic: true})
	if errors.Is(err, users.ErrDuplicateEmail) {
		_ = s.auditUser(ctx, sess.TenantID, sess.UserID, "staff.add", "", "deny")
		writeError(w, http.StatusConflict, phiguard.ErrInvalid)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	code, exp, err := s.newInvite(ctx, sess.TenantID, id, sess.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if aerr := s.auditUser(ctx, sess.TenantID, sess.UserID, "staff.add", id, "allow"); aerr != nil {
		s.logAttr("staff.add", "allow", phiguard.ErrInternal)
	}
	writeJSON(w, http.StatusCreated, setupCodeReply{ID: id, SetupCode: code, ExpiresAt: exp})
}

func (s *server) handleStaffAction(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	id, action := r.PathValue("id"), r.PathValue("action")
	if !ids.IsUUID(id) {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	}
	u, err := s.deps.Users.Get(ctx, sess.TenantID, id)
	if err != nil {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	}
	// An admin cannot lock themself out.
	if id == sess.UserID && (action == "disable" || action == "reset") {
		_ = s.auditUser(ctx, sess.TenantID, sess.UserID, "staff."+action, id, "deny")
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	switch action {
	case "disable":
		at := s.now().UTC()
		err = s.admin().SetDisabled(ctx, sess.TenantID, id, &at)
		if err == nil {
			_ = s.deps.Sessions.RevokeUser(ctx, sess.TenantID, id)
		}
		s.staffDone(w, r, sess, "staff.disable", id, err, nil)
	case "enable":
		err = s.admin().SetDisabled(ctx, sess.TenantID, id, nil)
		s.staffDone(w, r, sess, "staff.enable", id, err, nil)
	case "reset":
		err = s.admin().ResetSecondFactor(ctx, sess.TenantID, id)
		if err == nil && s.deps.Keys != nil {
			if keys, lerr := s.deps.Keys.ListActive(ctx, sess.TenantID, id); lerr == nil {
				for _, k := range keys {
					_ = s.deps.Keys.Remove(ctx, sess.TenantID, id, k.ID, s.now())
				}
			}
		}
		if err == nil {
			_ = s.deps.Sessions.RevokeUser(ctx, sess.TenantID, id)
		}
		var reply *setupCodeReply
		if err == nil {
			code, exp, ierr := s.newInvite(ctx, sess.TenantID, id, sess.UserID)
			err = ierr
			reply = &setupCodeReply{ID: id, SetupCode: code, ExpiresAt: exp}
		}
		s.staffDone(w, r, sess, "staff.reset", id, err, reply)
	case "invite":
		if u.MFAEnabled {
			writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
			return
		}
		code, exp, ierr := s.newInvite(ctx, sess.TenantID, id, sess.UserID)
		s.staffDone(w, r, sess, "staff.invite", id, ierr, &setupCodeReply{ID: id, SetupCode: code, ExpiresAt: exp})
	default:
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
	}
}

// staffDone audits a staff action and answers it.
func (s *server) staffDone(w http.ResponseWriter, r *http.Request, sess session.Session, action, id string, err error, reply *setupCodeReply) {
	outcome := "allow"
	if err != nil {
		outcome = "error"
	}
	if aerr := s.auditUser(r.Context(), sess.TenantID, sess.UserID, action, id, outcome); aerr != nil {
		s.logAttr(action, outcome, phiguard.ErrInternal)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	if reply != nil {
		writeJSON(w, http.StatusOK, reply)
		return
	}
	writeNoContent(w)
}
