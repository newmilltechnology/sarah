// Package formsvc is the forms module's service: it puts the staff checks,
// the owner's own policy, the field key and the audit chain in front of the
// store.
//
// Who may do what:
//   - Templates: every signed-in staff member reads them; an administrator
//     with a verified second step creates, edits, publishes and retires them.
//   - Responses: the owner's module decides first (its MayRead or MayWrite on
//     that record), then this module's class rule: front desk never reads or
//     writes a response of class P2 or P3, as the core policy denies front
//     desk P2.
//   - Void: an administrator who may write the owner.
//
// The property roles and unknown roles get nothing. Every write is audited
// with the change; every read, verify and refusal is audited on the chain.
// Errors returned are phiguard codes only.
package formsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// Audit object types, actions and outcomes. Events carry ids only.
const (
	ObjectTemplate = "forms.template"
	ObjectResponse = "forms.response"

	ActCreate  = ".create"
	ActDraft   = ".draft"
	ActPublish = ".publish"
	ActRetire  = ".retire"
	ActStart   = ".start"
	ActAnswers = ".answers"
	ActSubmit  = ".submit"
	ActSign    = ".sign"
	ActPDF     = ".pdf"
	ActVoid    = ".void"
	ActView    = ".view"
	ActList    = ".list"
	ActVerify  = ".verify"
	ActRefused = ".refused"

	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeError    = "error"
	OutcomeMatch    = "match"
	OutcomeMismatch = "mismatch"
)

// Owner is what the owner's module says about its records: the documents
// module's Owner, without importing it.
type Owner struct {
	Class    phiguard.Class
	Exists   func(ctx context.Context, tenantID, ownerID string) error
	MayRead  func(ctx context.Context, a authz.Actor, ownerID string) error
	MayWrite func(ctx context.Context, a authz.Actor, ownerID string) error
}

// Owners looks an owner type up; ok is false for a type no module
// registered.
type Owners func(ownerType string) (Owner, bool)

// Files stores the signed PDF on the response's owner, through the documents
// module, and reads back the SHA-256 the store recorded.
type Files interface {
	Put(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, pdf []byte) (documentID string, err error)
	SHA256(ctx context.Context, a authz.Actor, documentID string) (string, error)
}

// FileFuncs adapts two functions to Files, so a build can wire the
// documents module without this package importing it.
type FileFuncs struct {
	PutFunc    func(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, pdf []byte) (string, error)
	SHA256Func func(ctx context.Context, a authz.Actor, documentID string) (string, error)
}

// Put implements Files.
func (f FileFuncs) Put(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, pdf []byte) (string, error) {
	return f.PutFunc(ctx, a, ownerType, ownerID, title, pdf)
}

// SHA256 implements Files.
func (f FileFuncs) SHA256(ctx context.Context, a authz.Actor, documentID string) (string, error) {
	return f.SHA256Func(ctx, a, documentID)
}

// Renderer makes the signed PDF.
type Renderer func(d SignedDoc) ([]byte, error)

// SignedDoc is everything the signed PDF shows.
type SignedDoc struct {
	Response  forms.Response
	Version   forms.Version
	Answers   forms.Answers
	Signature forms.Signature
	Mark      forms.Mark
}

// Config is what New needs. Files and Render may be nil: then no PDF is
// made and verify checks the hash alone.
type Config struct {
	Store     Store
	Owners    Owners
	Files     Files
	Render    Renderer
	Settings  *settings.Settings
	Writer    *audit.Writer
	FieldKey  []byte
	Source    string
	Synthetic bool
	Clock     func() time.Time
	// Kick, when set, is called after each saved write, so the server's
	// audit relay moves the write's pending audit records into the chain.
	Kick func(tenantID string)
	// LinkOwnerType is the owner type whose records are portal link
	// subjects: a response a person signs through a portal link must belong
	// to that person's record of this type. "" turns portal signing off.
	LinkOwnerType string
}

// Service is the forms module's service.
type Service struct{ c Config }

// New checks cfg and returns a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Owners == nil || cfg.Settings == nil || cfg.Writer == nil || len(cfg.FieldKey) != 32 {
		return nil, errors.New("formsvc: store, owners, settings, audit writer and a 32-byte field key are required")
	}
	if ff, ok := cfg.Files.(FileFuncs); ok && (ff.PutFunc == nil || ff.SHA256Func == nil) {
		return nil, errors.New("formsvc: both file functions are required")
	}
	if (cfg.Files == nil) != (cfg.Render == nil) {
		return nil, errors.New("formsvc: files and render come together")
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &Service{c: cfg}, nil
}

func (s *Service) now() time.Time { return forms.Micro(s.c.Clock()) }

// saved maps a store write's error and kicks the audit relay after a
// write that was saved.
func (s *Service) saved(tenantID string, err error) error {
	if err != nil {
		return storeErr(err)
	}
	if s.c.Kick != nil {
		s.c.Kick(tenantID)
	}
	return nil
}

// staff: a signed-in, enabled member of one of the three staff roles.
func staff(a authz.Actor) bool {
	if a.Disabled || a.UserID == "" || !ids.IsUUID(a.TenantID) || !ids.IsUUID(a.UserID) {
		return false
	}
	switch a.Role {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk:
		return true
	}
	return false
}

// templateAdmin: an administrator with a verified second step.
func templateAdmin(a authz.Actor) bool {
	return staff(a) && a.Role == authz.RoleAdmin && a.MFAVerified
}

// classAllows applies this module's class rule after the owner's check.
func classAllows(a authz.Actor, c phiguard.Class) bool {
	if a.Role == authz.RoleFrontDesk && c >= phiguard.P2 {
		return false
	}
	return true
}

func (s *Service) event(a authz.Actor, object, act, id, outcome string, at time.Time) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: object + act, ObjectType: object,
		ObjectID: id, Outcome: outcome, Source: s.c.Source, At: at}
}

func (s *Service) record(ctx context.Context, a authz.Actor, object, act, id, outcome string) error {
	if !ids.IsUUID(a.TenantID) {
		return forms.ErrInternal
	}
	if err := s.c.Writer.Record(ctx, s.event(a, object, act, id, outcome, s.now())); err != nil {
		return forms.ErrInternal
	}
	return nil
}

// refuse audits a refusal and returns cause, or an internal error when the
// refusal could not be audited. A refusal without a tenant is not audited.
func (s *Service) refuse(ctx context.Context, a authz.Actor, object, id string, cause error) error {
	if !ids.IsUUID(a.TenantID) {
		return cause
	}
	if id == "" || !ids.IsUUID(id) {
		id = a.TenantID
	}
	if err := s.record(ctx, a, object, ActRefused, id, OutcomeDenied); err != nil {
		return err
	}
	return cause
}

// storeErr maps a store error to a client code.
func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, forms.ErrNotFound):
		return forms.ErrMissing
	case errors.Is(err, forms.ErrInvalid), errors.Is(err, forms.ErrConflict):
		return forms.ErrBadRequest
	}
	var ce *phiguard.ClientError
	if errors.As(err, &ce) {
		return err
	}
	return forms.ErrInternal
}

func newID() (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", forms.ErrInternal
	}
	return id, nil
}

// ---- Templates ----

// Templates lists the clinic's templates, drafts included.
func (s *Service) Templates(ctx context.Context, a authz.Actor) ([]forms.Template, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectTemplate, "", forms.ErrForbidden)
	}
	out, err := s.c.Store.Templates(ctx, a.TenantID)
	return out, storeErr(err)
}

// Template returns one template and its versions, oldest first.
func (s *Service) Template(ctx context.Context, a authz.Actor, id string) (forms.Template, []forms.Version, error) {
	if !staff(a) {
		return forms.Template{}, nil, s.refuse(ctx, a, ObjectTemplate, id, forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.Template{}, nil, forms.ErrMissing
	}
	t, err := s.c.Store.Template(ctx, a.TenantID, id)
	if err != nil {
		return forms.Template{}, nil, storeErr(err)
	}
	vs, err := s.c.Store.Versions(ctx, a.TenantID, id)
	if err != nil {
		return forms.Template{}, nil, storeErr(err)
	}
	return t, vs, nil
}

// Version returns one published version.
func (s *Service) Version(ctx context.Context, a authz.Actor, id string) (forms.Version, error) {
	if !staff(a) {
		return forms.Version{}, s.refuse(ctx, a, ObjectTemplate, "", forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.Version{}, forms.ErrMissing
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, id)
	return v, storeErr(err)
}

// CreateTemplate files a new, active template with no draft.
func (s *Service) CreateTemplate(ctx context.Context, a authz.Actor, name string) (forms.Template, error) {
	if !templateAdmin(a) {
		return forms.Template{}, s.refuse(ctx, a, ObjectTemplate, "", forms.ErrForbidden)
	}
	name, err := forms.CheckName(name)
	if err != nil {
		return forms.Template{}, forms.ErrBadRequest
	}
	id, err := newID()
	if err != nil {
		return forms.Template{}, err
	}
	now := s.now()
	t := forms.Template{ID: id, TenantID: a.TenantID, Name: name, Status: forms.TemplateActive,
		CreatedBy: a.UserID, CreatedAt: now, Synthetic: s.c.Synthetic}
	ev := s.event(a, ObjectTemplate, ActCreate, id, OutcomeAllowed, now)
	if err := s.saved(a.TenantID, s.c.Store.CreateTemplate(ctx, t, []audit.Event{ev})); err != nil {
		return forms.Template{}, err
	}
	return t, nil
}

// SaveDraft checks and saves an active template's draft.
func (s *Service) SaveDraft(ctx context.Context, a authz.Actor, id string, d forms.Definition) (forms.Definition, error) {
	if !templateAdmin(a) {
		return forms.Definition{}, s.refuse(ctx, a, ObjectTemplate, id, forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.Definition{}, forms.ErrMissing
	}
	d, err := forms.CheckDefinition(d)
	if err != nil {
		return forms.Definition{}, forms.ErrBadRequest
	}
	now := s.now()
	ev := s.event(a, ObjectTemplate, ActDraft, id, OutcomeAllowed, now)
	if err := s.saved(a.TenantID, s.c.Store.SaveDraft(ctx, a.TenantID, id, d, a.UserID, now, []audit.Event{ev})); err != nil {
		return forms.Definition{}, err
	}
	return d, nil
}

// Publish freezes the draft as the next version.
func (s *Service) Publish(ctx context.Context, a authz.Actor, id string) (forms.Version, error) {
	if !templateAdmin(a) {
		return forms.Version{}, s.refuse(ctx, a, ObjectTemplate, id, forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.Version{}, forms.ErrMissing
	}
	t, err := s.c.Store.Template(ctx, a.TenantID, id)
	if err != nil {
		return forms.Version{}, storeErr(err)
	}
	if t.Status != forms.TemplateActive || t.Draft == nil {
		return forms.Version{}, forms.ErrBadRequest
	}
	d, err := forms.CheckDefinition(*t.Draft)
	if err != nil {
		return forms.Version{}, forms.ErrInternal
	}
	sum, err := d.SHA256()
	if err != nil {
		return forms.Version{}, forms.ErrInternal
	}
	vid, err := newID()
	if err != nil {
		return forms.Version{}, err
	}
	now := s.now()
	v := forms.Version{ID: vid, TenantID: a.TenantID, TemplateID: id, TemplateName: t.Name, Definition: d,
		DefinitionSHA256: sum, PublishedBy: a.UserID, PublishedAt: now}
	ev := s.event(a, ObjectTemplate, ActPublish, id, OutcomeAllowed, now)
	v, err = s.c.Store.Publish(ctx, v, []audit.Event{ev})
	if err := s.saved(a.TenantID, err); err != nil {
		return forms.Version{}, err
	}
	return v, nil
}

// Retire stops new responses to a template; existing ones are unaffected.
func (s *Service) Retire(ctx context.Context, a authz.Actor, id string) error {
	if !templateAdmin(a) {
		return s.refuse(ctx, a, ObjectTemplate, id, forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.ErrMissing
	}
	ev := s.event(a, ObjectTemplate, ActRetire, id, OutcomeAllowed, s.now())
	return s.saved(a.TenantID, s.c.Store.Retire(ctx, a.TenantID, id, []audit.Event{ev}))
}

// ---- Responses ----

// ownerCheck looks the owner up and runs its check, then the class rule.
// An unknown owner type, a malformed id or a missing record is not found.
func (s *Service) ownerCheck(ctx context.Context, a authz.Actor, ownerType, ownerID string, write bool, c phiguard.Class) (Owner, error) {
	if !forms.ValidOwner(ownerType, ownerID) {
		return Owner{}, forms.ErrMissing
	}
	o, ok := s.c.Owners(ownerType)
	if !ok || o.Exists == nil || o.MayRead == nil || o.MayWrite == nil {
		return Owner{}, forms.ErrMissing
	}
	if err := o.Exists(ctx, a.TenantID, ownerID); err != nil {
		return Owner{}, forms.ErrMissing
	}
	may := o.MayRead
	if write {
		may = o.MayWrite
	}
	if err := may(ctx, a, ownerID); err != nil {
		return Owner{}, forms.ErrForbidden
	}
	if o.Class > c {
		c = o.Class
	}
	if !classAllows(a, c) {
		return Owner{}, forms.ErrForbidden
	}
	return o, nil
}

// response loads a response and checks the actor may read or write it. A
// refusal is audited.
func (s *Service) response(ctx context.Context, a authz.Actor, id string, write bool) (forms.Response, []byte, error) {
	if !staff(a) {
		return forms.Response{}, nil, s.refuse(ctx, a, ObjectResponse, id, forms.ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return forms.Response{}, nil, forms.ErrMissing
	}
	r, sealed, err := s.c.Store.Response(ctx, a.TenantID, id)
	if err != nil {
		return forms.Response{}, nil, storeErr(err)
	}
	if _, err := s.ownerCheck(ctx, a, r.OwnerType, r.OwnerID, write, r.Class); err != nil {
		return forms.Response{}, nil, s.refuse(ctx, a, ObjectResponse, id, err)
	}
	return r, sealed, nil
}

func (s *Service) seal(tenantID, responseID string, ans forms.Answers) ([]byte, error) {
	b, err := ans.Canonical()
	if err != nil {
		return nil, forms.ErrInternal
	}
	out, err := fieldcrypt.Seal(s.c.FieldKey, b, forms.AnswersAAD(tenantID, responseID))
	if err != nil {
		return nil, forms.ErrInternal
	}
	return out, nil
}

func (s *Service) open(tenantID, responseID string, sealed []byte) (forms.Answers, error) {
	if len(sealed) == 0 {
		return forms.Answers{}, nil
	}
	b, err := fieldcrypt.Open(s.c.FieldKey, sealed, forms.AnswersAAD(tenantID, responseID))
	if err != nil {
		return nil, forms.ErrInternal
	}
	return forms.ParseAnswers(b)
}

// StartInput names the version and the owner of a new response, and the
// response it amends, if any.
type StartInput struct {
	VersionID string
	OwnerType string
	OwnerID   string
	Amends    string
}

// StartResponse files a draft response to a published version of an active
// template. An amendment names a submitted or signed response of the same
// owner and template.
func (s *Service) StartResponse(ctx context.Context, a authz.Actor, in StartInput) (forms.Response, error) {
	if !staff(a) {
		return forms.Response{}, s.refuse(ctx, a, ObjectResponse, "", forms.ErrForbidden)
	}
	if !ids.IsUUID(in.VersionID) || (in.Amends != "" && !ids.IsUUID(in.Amends)) {
		return forms.Response{}, forms.ErrBadRequest
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, in.VersionID)
	if err != nil {
		return forms.Response{}, storeErr(err)
	}
	t, err := s.c.Store.Template(ctx, a.TenantID, v.TemplateID)
	if err != nil {
		return forms.Response{}, storeErr(err)
	}
	if t.Status != forms.TemplateActive {
		return forms.Response{}, forms.ErrBadRequest
	}
	class := v.Definition.Class()
	o, err := s.ownerCheck(ctx, a, in.OwnerType, in.OwnerID, true, class)
	if err != nil {
		return forms.Response{}, s.refuse(ctx, a, ObjectResponse, "", err)
	}
	if o.Class > class {
		class = o.Class
	}
	if in.Amends != "" {
		old, _, err := s.c.Store.Response(ctx, a.TenantID, in.Amends)
		if err != nil {
			return forms.Response{}, storeErr(err)
		}
		if old.OwnerType != in.OwnerType || old.OwnerID != in.OwnerID || old.TemplateID != v.TemplateID ||
			(old.Status != forms.StatusSubmitted && old.Status != forms.StatusSigned) {
			return forms.Response{}, forms.ErrBadRequest
		}
	}
	id, err := newID()
	if err != nil {
		return forms.Response{}, err
	}
	now := s.now()
	r := forms.Response{ID: id, TenantID: a.TenantID, TemplateID: v.TemplateID, TemplateName: t.Name, VersionID: v.ID,
		Version: v.Version, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Class: class, Status: forms.StatusDraft,
		Amends: in.Amends, CreatedBy: a.UserID, CreatedAt: now, Synthetic: s.c.Synthetic}
	ev := s.event(a, ObjectResponse, ActStart, id, OutcomeAllowed, now)
	if err := s.saved(a.TenantID, s.c.Store.CreateResponse(ctx, r, []audit.Event{ev})); err != nil {
		return forms.Response{}, err
	}
	return r, nil
}

// SaveAnswers checks a draft's answers, allowing missing required ones, and
// saves them sealed.
func (s *Service) SaveAnswers(ctx context.Context, a authz.Actor, id string, ans forms.Answers) error {
	r, _, err := s.response(ctx, a, id, true)
	if err != nil {
		return err
	}
	if r.Status != forms.StatusDraft {
		return forms.ErrBadRequest
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, r.VersionID)
	if err != nil {
		return storeErr(err)
	}
	clean, err := v.Definition.ValidateDraft(ans)
	if err != nil {
		return answerErr(err)
	}
	sealed, err := s.seal(a.TenantID, id, clean)
	if err != nil {
		return err
	}
	ev := s.event(a, ObjectResponse, ActAnswers, id, OutcomeAllowed, s.now())
	return s.saved(a.TenantID, s.c.Store.SaveAnswers(ctx, a.TenantID, id, sealed, []audit.Event{ev}))
}

// answerErr keeps an AnswerError (field key and problem, never the answer)
// for the caller and maps anything else to a bad request.
func answerErr(err error) error {
	var ae *forms.AnswerError
	if errors.As(err, &ae) {
		return &AnswerProblem{Key: ae.Key, Problem: ae.Problem}
	}
	return forms.ErrBadRequest
}

// AnswerProblem is a refused answer as the caller sees it: the code
// "invalid" plus the field key and the problem, never the answer.
type AnswerProblem struct {
	Key     string
	Problem string
}

func (e *AnswerProblem) Error() string { return string(phiguard.ErrInvalid) }

// Unwrap makes an AnswerProblem a bad request.
func (e *AnswerProblem) Unwrap() error { return forms.ErrBadRequest }

// Submit checks a draft's saved answers in full and makes them final.
func (s *Service) Submit(ctx context.Context, a authz.Actor, id string) error {
	r, sealed, err := s.response(ctx, a, id, true)
	if err != nil {
		return err
	}
	if r.Status != forms.StatusDraft {
		return forms.ErrBadRequest
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, r.VersionID)
	if err != nil {
		return storeErr(err)
	}
	ans, err := s.open(a.TenantID, id, sealed)
	if err != nil {
		return err
	}
	clean, err := v.Definition.Validate(ans)
	if err != nil {
		return answerErr(err)
	}
	if len(clean) == 0 {
		return forms.ErrBadRequest
	}
	resealed, err := s.seal(a.TenantID, id, clean)
	if err != nil {
		return err
	}
	now := s.now()
	ev := s.event(a, ObjectResponse, ActSubmit, id, OutcomeAllowed, now)
	return s.saved(a.TenantID, s.c.Store.Submit(ctx, a.TenantID, id, resealed, now, []audit.Event{ev}))
}

// List lists one owner's responses the actor may read, newest first,
// without answers. The read is audited.
func (s *Service) List(ctx context.Context, a authz.Actor, ownerType, ownerID string) ([]forms.Response, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectResponse, "", forms.ErrForbidden)
	}
	if _, err := s.ownerCheck(ctx, a, ownerType, ownerID, false, phiguard.P1); err != nil {
		return nil, s.refuse(ctx, a, ObjectResponse, "", err)
	}
	rs, err := s.c.Store.Responses(ctx, a.TenantID, ownerType, ownerID)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]forms.Response, 0, len(rs))
	for _, r := range rs {
		if classAllows(a, r.Class) {
			out = append(out, r)
		}
	}
	if err := s.record(ctx, a, ObjectResponse, ActList, a.TenantID, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Full is one response as a reader sees it.
type Full struct {
	Response  forms.Response
	Version   forms.Version
	Answers   forms.Answers
	Signature *forms.Signature
	Mark      *forms.Mark
}

// Get returns a response with its answers, version and signature. The read
// is audited; a read that cannot be audited returns nothing.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (Full, error) {
	r, sealed, err := s.response(ctx, a, id, false)
	if err != nil {
		return Full{}, err
	}
	f, err := s.full(ctx, r, sealed)
	if err != nil {
		return Full{}, err
	}
	if err := s.record(ctx, a, ObjectResponse, ActView, id, OutcomeAllowed); err != nil {
		return Full{}, err
	}
	return f, nil
}

func (s *Service) full(ctx context.Context, r forms.Response, sealed []byte) (Full, error) {
	v, err := s.c.Store.Version(ctx, r.TenantID, r.VersionID)
	if err != nil {
		return Full{}, storeErr(err)
	}
	ans, err := s.open(r.TenantID, r.ID, sealed)
	if err != nil {
		return Full{}, err
	}
	f := Full{Response: r, Version: v, Answers: ans}
	sig, markSealed, err := s.c.Store.Signature(ctx, r.TenantID, r.ID)
	switch {
	case errors.Is(err, forms.ErrNotFound):
		return f, nil
	case err != nil:
		return Full{}, storeErr(err)
	}
	m, err := s.openMark(sig, markSealed)
	if err != nil {
		return Full{}, err
	}
	f.Signature, f.Mark = &sig, &m
	return f, nil
}

func (s *Service) openMark(sig forms.Signature, sealed []byte) (forms.Mark, error) {
	b, err := fieldcrypt.Open(s.c.FieldKey, sealed, forms.MarkAAD(sig.TenantID, sig.ID))
	if err != nil {
		return forms.Mark{}, forms.ErrInternal
	}
	m, err := forms.ParseMark(b)
	if err != nil {
		return forms.Mark{}, forms.ErrInternal
	}
	return m, nil
}

// Void voids a response; only an administrator may.
func (s *Service) Void(ctx context.Context, a authz.Actor, id, reason string) error {
	if !staff(a) || a.Role != authz.RoleAdmin {
		return s.refuse(ctx, a, ObjectResponse, id, forms.ErrForbidden)
	}
	if !forms.ValidVoidReason(reason) {
		return forms.ErrBadRequest
	}
	r, _, err := s.response(ctx, a, id, true)
	if err != nil {
		return err
	}
	if r.Status == forms.StatusVoided {
		return forms.ErrBadRequest
	}
	now := s.now()
	ev := s.event(a, ObjectResponse, ActVoid, id, OutcomeAllowed, now)
	return s.saved(a.TenantID, s.c.Store.Void(ctx, a.TenantID, id, a.UserID, reason, now, []audit.Event{ev}))
}

// ---- Signing ----

// SignInput is what the signer gives. Consent must be true.
type SignInput struct {
	Mark       forms.Mark
	SignerKind string
	Consent    bool
}

// Sign signs a submitted response to a version that asks for a signature.
// The server sets the time and computes the document hash; then, when files
// are wired, it makes the signed PDF and stores it on the owner. A PDF that
// cannot be stored leaves the signature in place, audited as an error.
func (s *Service) Sign(ctx context.Context, a authz.Actor, id string, in SignInput) (forms.Signature, error) {
	r, sealed, err := s.response(ctx, a, id, true)
	if err != nil {
		return forms.Signature{}, err
	}
	if r.Status != forms.StatusSubmitted || !in.Consent || !forms.ValidSignerKind(in.SignerKind) {
		return forms.Signature{}, forms.ErrBadRequest
	}
	mark, err := forms.CheckMark(in.Mark)
	if err != nil {
		return forms.Signature{}, forms.ErrBadRequest
	}
	kinds, err := s.c.Settings.Get(ctx, a.TenantID, forms.SettingSignatureKinds)
	if err != nil {
		return forms.Signature{}, forms.ErrInternal
	}
	if !forms.KindAllowed(kinds, mark.Kind) {
		return forms.Signature{}, forms.ErrBadRequest
	}
	consent, err := s.c.Settings.Get(ctx, a.TenantID, forms.SettingConsentText)
	if err != nil {
		return forms.Signature{}, forms.ErrInternal
	}
	if consent = strings.TrimSpace(consent); consent == "" {
		consent = forms.DefaultConsentText
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, r.VersionID)
	if err != nil {
		return forms.Signature{}, storeErr(err)
	}
	if v.Definition.Signature != forms.SignatureOneSigner {
		return forms.Signature{}, forms.ErrBadRequest
	}
	ans, err := s.open(a.TenantID, id, sealed)
	if err != nil {
		return forms.Signature{}, err
	}
	sid, err := newID()
	if err != nil {
		return forms.Signature{}, err
	}
	now := s.now()
	sig := forms.Signature{ID: sid, TenantID: a.TenantID, ResponseID: id, Kind: mark.Kind, SignerKind: in.SignerKind,
		SignerUserID: a.UserID, IdentityCheck: forms.IdentityStaffSession, ConsentText: consent, SignedAt: now,
		Synthetic: s.c.Synthetic}
	sum, err := forms.DocumentSHA256(signedOf(r, v, ans, sig, mark))
	if err != nil {
		return forms.Signature{}, forms.ErrInternal
	}
	sig.DocumentSHA256 = sum
	mb, err := mark.Canonical()
	if err != nil {
		return forms.Signature{}, forms.ErrInternal
	}
	markSealed, err := fieldcrypt.Seal(s.c.FieldKey, mb, forms.MarkAAD(a.TenantID, sid))
	if err != nil {
		return forms.Signature{}, forms.ErrInternal
	}
	ev := s.event(a, ObjectResponse, ActSign, id, OutcomeAllowed, now)
	if err := s.saved(a.TenantID, s.c.Store.Sign(ctx, sig, markSealed, []audit.Event{ev})); err != nil {
		return forms.Signature{}, err
	}
	r.Status, r.SignedAt = forms.StatusSigned, &now
	if s.c.Files != nil {
		sig = s.storePDF(ctx, a, SignedDoc{Response: r, Version: v, Answers: ans, Signature: sig, Mark: mark})
	}
	return sig, nil
}

// storePDF renders and stores the signed PDF and records it on the
// signature. Any failure is audited as an error and leaves sig as it was.
func (s *Service) storePDF(ctx context.Context, a authz.Actor, d SignedDoc) forms.Signature {
	sig := d.Signature
	fail := func() forms.Signature {
		_ = s.record(ctx, a, ObjectResponse, ActPDF, sig.ResponseID, OutcomeError)
		return sig
	}
	pdf, err := s.c.Render(d)
	if err != nil || len(pdf) == 0 {
		return fail()
	}
	title := "Signed form: " + d.Version.TemplateName
	docID, err := s.c.Files.Put(ctx, a, d.Response.OwnerType, d.Response.OwnerID, title, pdf)
	if err != nil || !forms.ValidOwnerID(docID) {
		return fail()
	}
	sum := sha256Hex(pdf)
	ev := s.event(a, ObjectResponse, ActPDF, sig.ResponseID, OutcomeAllowed, s.now())
	if err := s.saved(a.TenantID, s.c.Store.SetPDF(ctx, a.TenantID, sig.ID, docID, sum, []audit.Event{ev})); err != nil {
		return fail()
	}
	sig.PDFDocumentID, sig.PDFSHA256 = docID, sum
	return sig
}

// MakePDF makes and stores the signed PDF of a signed response that has
// none yet: one signed through a portal link, which has no staff member to
// store it as, or one whose PDF could not be stored when it was signed. The
// actor needs write on the response's owner.
func (s *Service) MakePDF(ctx context.Context, a authz.Actor, id string) (forms.Signature, error) {
	if s.c.Files == nil {
		return forms.Signature{}, forms.ErrBadRequest
	}
	r, sealed, err := s.response(ctx, a, id, true)
	if err != nil {
		return forms.Signature{}, err
	}
	if r.Status != forms.StatusSigned {
		return forms.Signature{}, forms.ErrBadRequest
	}
	f, err := s.full(ctx, r, sealed)
	if err != nil {
		return forms.Signature{}, err
	}
	if f.Signature == nil || f.Signature.PDFDocumentID != "" {
		return forms.Signature{}, forms.ErrBadRequest
	}
	sig := s.storePDF(ctx, a, SignedDoc{Response: r, Version: f.Version, Answers: f.Answers, Signature: *f.Signature, Mark: *f.Mark})
	if sig.PDFDocumentID == "" {
		return forms.Signature{}, forms.ErrInternal
	}
	return sig, nil
}

func signedOf(r forms.Response, v forms.Version, ans forms.Answers, sig forms.Signature, m forms.Mark) forms.Signed {
	return forms.Signed{TenantID: r.TenantID, ResponseID: r.ID, VersionID: v.ID, DefinitionSHA256: v.DefinitionSHA256,
		Answers: ans, Statement: v.Definition.Statement, ConsentText: sig.ConsentText, Mark: m,
		SignerKind: sig.SignerKind, SignerUserID: sig.SignerUserID, PortalLinkID: sig.PortalLinkID,
		IdentityCheck: sig.IdentityCheck, SignedAt: sig.SignedAt}
}

// Check is the result of Verify. PDF is nil when no PDF was stored or files
// are not wired.
type Check struct {
	Match bool
	PDF   *bool
}

// Verify rebuilds a signed response's document hash from the stored record
// and compares it, and the stored PDF's SHA-256 when there is one. It checks
// the version's definition hash too. The check is audited with its result.
func (s *Service) Verify(ctx context.Context, a authz.Actor, id string) (Check, error) {
	r, sealed, err := s.response(ctx, a, id, false)
	if err != nil {
		return Check{}, err
	}
	f, err := s.full(ctx, r, sealed)
	if err != nil {
		return Check{}, err
	}
	if f.Signature == nil {
		return Check{}, forms.ErrBadRequest
	}
	defSum, err := f.Version.Definition.SHA256()
	if err != nil {
		return Check{}, forms.ErrInternal
	}
	sum, err := forms.DocumentSHA256(signedOf(r, f.Version, f.Answers, *f.Signature, *f.Mark))
	if err != nil {
		return Check{}, forms.ErrInternal
	}
	c := Check{Match: sum == f.Signature.DocumentSHA256 && defSum == f.Version.DefinitionSHA256}
	if f.Signature.PDFDocumentID != "" && s.c.Files != nil {
		got, err := s.c.Files.SHA256(ctx, a, f.Signature.PDFDocumentID)
		ok := err == nil && got == f.Signature.PDFSHA256
		c.PDF = &ok
	}
	outcome := OutcomeMatch
	if !c.Match || (c.PDF != nil && !*c.PDF) {
		outcome = OutcomeMismatch
	}
	if err := s.record(ctx, a, ObjectResponse, ActVerify, id, outcome); err != nil {
		return Check{}, err
	}
	return c, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
