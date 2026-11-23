package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Policies gives a tenant's policy (pgpolicy.Source in the server). The
// gate reads its tenant and switches only.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// Auditor appends to the audit chain (*audit.Writer in the server).
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// Audit actions, object types and source. Events carry ids and codes only;
// the ai_requests row they point at holds the backend, the model id and
// sha256, the input and output sha256, the token counts and the times.
const (
	ActionRequest   = "ai.request"
	ActionRefused   = "ai.refused"
	ActionComplete  = "ai.complete"
	ActionFailed    = "ai.failed"
	ActionView      = "ai.view"
	ActionUsed      = "ai.used"
	ActionEdited    = "ai.edited"
	ActionDiscarded = "ai.discarded"

	ObjectAction     = "ai.action"
	ObjectSuggestion = "ai.suggestion"
	Source           = "ai"

	// OutcomeMissing and OutcomeDenied tell apart, in the audit chain only,
	// the two refusals the caller sees as not_found.
	OutcomeMissing = "missing"
	OutcomeDenied  = "denied"
	OutcomeAllowed = "allowed"
)

// Deps are what a Service needs. Backend nil means no endpoint is set:
// requests answer CodeUnavailable.
type Deps struct {
	Registry  *Registry
	Store     Store
	Policies  Policies
	Auditor   Auditor
	Settings  SettingsReader // nil: the defaults
	FieldKey  []byte
	Backend   Backend
	Synthetic bool
	Clock     func() time.Time
	NewID     func() (string, error)
}

// Service is the gateway: it checks, audits and queues requests, and its
// worker runs them on the backend.
type Service struct {
	d     Deps
	queue chan job
}

// ErrDeps is returned by New when a dependency is missing.
var ErrDeps = errors.New("ai: missing dependency")

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Registry == nil || d.Store == nil || d.Policies == nil || d.Auditor == nil || len(d.FieldKey) != 32 {
		return nil, ErrDeps
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.NewID == nil {
		d.NewID = ids.NewUUID
	}
	return &Service{d: d, queue: make(chan job, QueueCap)}, nil
}

// Available reports whether a backend is configured.
func (s *Service) Available() bool { return s.d.Backend != nil }

var subjectRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// gate checks the actor before anything is read, in reporting's order: a
// tenant and a user, not disabled, a known role, the tenant's own policy,
// and the second sign-in step when the tenant's mfa switch is Full. The
// action's own roles are checked after, as not_found.
func (s *Service) gate(ctx context.Context, a authz.Actor) error {
	if a.TenantID == "" || a.UserID == "" {
		return clientErr(phiguard.ErrUnauthenticated)
	}
	if a.Disabled || !authz.KnownRole(a.Role) {
		return clientErr(phiguard.ErrForbidden)
	}
	p, err := s.d.Policies.Policy(ctx, a.TenantID)
	if err != nil {
		return clientErr(phiguard.ErrInternal)
	}
	if p.Tenant.ID != a.TenantID {
		return clientErr(phiguard.ErrForbidden)
	}
	if p.Tenant.Switches.MFA == switches.Full && !a.MFAVerified {
		return clientErr(phiguard.ErrForbidden)
	}
	return nil
}

func hasRole(roles []authz.Role, r authz.Role) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

// record writes one event; a failure is the internal code (fail closed).
func (s *Service) record(ctx context.Context, e audit.Event) error {
	if e.Source == "" {
		e.Source = Source
	}
	if err := s.d.Auditor.Record(ctx, e); err != nil {
		return clientErr(phiguard.ErrInternal)
	}
	return nil
}

// refuse audits a refusal as ai.refused and returns err. outcome is the
// code, or OutcomeMissing / OutcomeDenied for a not found. Without a
// tenant there is no chain to write to. A failed audit write is internal.
func (s *Service) refuse(ctx context.Context, a authz.Actor, objectType, objectID, outcome string, err error) error {
	if a.TenantID == "" {
		return err
	}
	if outcome == "" {
		outcome = string(phiguard.ClientOf(err).Code)
	}
	if aerr := s.record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: ActionRefused,
		ObjectType: objectType, ObjectID: objectID, Outcome: outcome}); aerr != nil {
		return aerr
	}
	return err
}

// Actions lists the actions of module (every module when "") that a may
// ask for, and whether the backend is there. It names actions only, reads
// no record and is not audited.
func (s *Service) Actions(ctx context.Context, a authz.Actor, module string) (bool, []ActionInfo, error) {
	if err := s.gate(ctx, a); err != nil {
		return false, nil, err
	}
	out := []ActionInfo{}
	for _, act := range s.d.Registry.all() {
		if (module == "" || act.Module == module) && hasRole(act.Roles, a.Role) {
			out = append(out, ActionInfo{ID: act.ID, Title: act.Title, Output: act.Output})
		}
	}
	return s.Available(), out, nil
}

// inputHash is the sha256 of the parts, each field, label and text behind
// its length, so two different inputs never hash alike.
func inputHash(parts []Part) string {
	h := sha256.New()
	for _, p := range parts {
		for _, s := range []string{p.Field, p.Label, p.Text} {
			var n [8]byte
			l := uint64(len(s))
			for i := 7; i >= 0; i-- {
				n[i] = byte(l)
				l >>= 8
			}
			h.Write(n[:])
			h.Write([]byte(s))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// checkParts holds Input's answer to the action: every field declared, each
// field's class within the action's and the backend's ceiling, and the
// total within the action's cap and the clinic's.
func (s *Service) checkParts(ctx context.Context, a authz.Actor, act Action, parts []Part) error {
	declared := map[string]bool{}
	for _, f := range act.Fields {
		declared[f] = true
	}
	ceiling := s.d.Backend.Ceiling()
	limit := act.MaxInputChars
	if n := intOf(ctx, s.d.Settings, a.TenantID, SettingMaxInputChars); n < limit {
		limit = n
	}
	total := 0
	for _, p := range parts {
		if !declared[p.Field] {
			return clientErr(CodeClass)
		}
		class, ok := phiguard.ClassOf(p.Field)
		if !ok || class > act.MaxClass || class > ceiling || class > MaxActionClass {
			return clientErr(CodeClass)
		}
		if !utf8.ValidString(p.Text) || !utf8.ValidString(p.Label) {
			return clientErr(phiguard.ErrInternal)
		}
		total += utf8.RuneCountInString(p.Text) + utf8.RuneCountInString(p.Label)
		if total > limit {
			return clientErr(CodeTooLarge)
		}
	}
	return nil
}

// Request checks, audits and queues one suggestion of action actionID on
// the record subjectID, as a. In order: the gate; the action and a's role
// in it; the backend; the rate limits (from the ai_requests rows) and the
// queue; Input, as a; what Input returned; the ai.request event; the queue.
// Every refusal is audited as ai.refused; a failed audit write stops the
// request.
func (s *Service) Request(ctx context.Context, a authz.Actor, actionID, subjectID string) (Suggestion, error) {
	act, known := s.d.Registry.get(actionID)
	objectID := ""
	if known {
		objectID = actionID // never write an id the caller made up
	}
	refuse := func(outcome string, err error) (Suggestion, error) {
		return Suggestion{}, s.refuse(ctx, a, ObjectAction, objectID, outcome, err)
	}
	if err := s.gate(ctx, a); err != nil {
		return refuse("", err)
	}
	if !known {
		return refuse(OutcomeMissing, clientErr(phiguard.ErrNotFound))
	}
	if !hasRole(act.Roles, a.Role) {
		return refuse(OutcomeDenied, clientErr(phiguard.ErrNotFound))
	}
	if s.d.Backend == nil {
		return refuse("", clientErr(CodeUnavailable))
	}
	if !subjectRE.MatchString(subjectID) {
		return refuse("", clientErr(phiguard.ErrInvalid))
	}
	now := s.d.Clock().UTC()
	hour := now.Add(-time.Hour)
	mine, err := s.d.Store.CountSince(ctx, a.TenantID, a.UserID, hour)
	if err != nil {
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	if mine >= intOf(ctx, s.d.Settings, a.TenantID, SettingMaxPerUserPerHour) {
		return refuse("", clientErr(CodeLimit))
	}
	all, err := s.d.Store.CountSince(ctx, a.TenantID, "", hour)
	if err != nil {
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	if all >= intOf(ctx, s.d.Settings, a.TenantID, SettingMaxPerTenantPerHour) {
		return refuse("", clientErr(CodeLimit))
	}
	pending, err := s.d.Store.CountPending(ctx, a.TenantID)
	if err != nil {
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	if pending >= intOf(ctx, s.d.Settings, a.TenantID, SettingMaxQueued) {
		return refuse("", clientErr(CodeBusy))
	}
	parts, err := act.Input(ctx, a, subjectID)
	if err != nil {
		code := phiguard.ClientOf(err).Code
		if code == phiguard.ErrForbidden || code == phiguard.ErrNotFound {
			return refuse(OutcomeDenied, clientErr(phiguard.ErrNotFound))
		}
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	if err := s.checkParts(ctx, a, act, parts); err != nil {
		return refuse("", err)
	}
	id, err := s.d.NewID()
	if err != nil {
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	if err := s.record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: ActionRequest,
		ObjectType: ObjectSuggestion, ObjectID: id, Outcome: OutcomeAllowed}); err != nil {
		return Suggestion{}, err
	}
	row := RequestRow{ID: id, TenantID: a.TenantID, ActionID: act.ID, ActorID: a.UserID, SubjectType: act.Module,
		SubjectID: subjectID, Status: StatusQueued, InputSHA256: inputHash(parts), CreatedAt: now, Synthetic: s.d.Synthetic}
	if err := s.d.Store.Insert(ctx, row); err != nil {
		return refuse("", clientErr(phiguard.ErrInternal))
	}
	select {
	case s.queue <- job{tenantID: a.TenantID, id: id, act: act, parts: parts}:
	default:
		// The queue is full: the row never runs; end it as failed now.
		_ = s.d.Store.Start(ctx, a.TenantID, id, now)
		_ = s.d.Store.Finish(ctx, a.TenantID, id, Finish{Status: StatusFailed, Code: string(CodeBusy), At: now})
		return refuse("", clientErr(CodeBusy))
	}
	return Suggestion{ID: id, ActionID: act.ID, SubjectID: subjectID, Status: StatusQueued, CreatedAt: now}, nil
}

// own reads suggestion id for a: only its requester may; any other, and a
// missing one, is not_found, audited as ai.refused (denied or missing).
func (s *Service) own(ctx context.Context, a authz.Actor, id string) (RequestRow, error) {
	if err := s.gate(ctx, a); err != nil {
		return RequestRow{}, s.refuse(ctx, a, ObjectSuggestion, "", "", err)
	}
	if !ids.IsUUID(id) {
		return RequestRow{}, s.refuse(ctx, a, ObjectSuggestion, "", OutcomeMissing, clientErr(phiguard.ErrNotFound))
	}
	row, err := s.d.Store.Get(ctx, a.TenantID, id)
	if errors.Is(err, ErrStoreNotFound) {
		return RequestRow{}, s.refuse(ctx, a, ObjectSuggestion, "", OutcomeMissing, clientErr(phiguard.ErrNotFound))
	}
	if err != nil {
		return RequestRow{}, s.refuse(ctx, a, ObjectSuggestion, "", "", clientErr(phiguard.ErrInternal))
	}
	if row.ActorID != a.UserID {
		return RequestRow{}, s.refuse(ctx, a, ObjectSuggestion, id, OutcomeDenied, clientErr(phiguard.ErrNotFound))
	}
	return row, nil
}

// open returns a ready row's output, or ok false when it has expired or
// been blanked.
func (s *Service) open(ctx context.Context, row RequestRow, now time.Time) (sealedOutput, *time.Time, bool, error) {
	o, err := s.d.Store.Output(ctx, row.TenantID, row.ID)
	if errors.Is(err, ErrStoreNotFound) {
		return sealedOutput{}, nil, false, nil
	}
	if err != nil {
		return sealedOutput{}, nil, false, clientErr(phiguard.ErrInternal)
	}
	exp := o.ExpiresAt
	if !exp.After(now) || len(o.OutputEnc) == 0 {
		return sealedOutput{}, &exp, false, nil
	}
	plain, err := fieldcrypt.Open(s.d.FieldKey, o.OutputEnc, OutputAAD(row.TenantID, row.ID))
	if err != nil {
		return sealedOutput{}, nil, false, clientErr(phiguard.ErrInternal)
	}
	var so sealedOutput
	if err := json.Unmarshal(plain, &so); err != nil {
		return sealedOutput{}, nil, false, clientErr(phiguard.ErrInternal)
	}
	return so, &exp, true, nil
}

// Get returns suggestion id to its requester, with its content while it
// is ready. Every read is audited as ai.view before it is returned.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (Suggestion, error) {
	row, err := s.own(ctx, a, id)
	if err != nil {
		return Suggestion{}, err
	}
	now := s.d.Clock().UTC()
	out := Suggestion{ID: row.ID, ActionID: row.ActionID, SubjectID: row.SubjectID, Status: row.Status, Code: row.Code,
		CreatedAt: row.CreatedAt}
	if row.Status == StatusReady {
		so, exp, ok, err := s.open(ctx, row, now)
		if err != nil {
			return Suggestion{}, s.refuse(ctx, a, ObjectSuggestion, id, "", err)
		}
		out.ExpiresAt = exp
		if ok {
			suggestionOf(&out, so)
		} else {
			out.Status = StatusExpired
		}
	}
	if err := s.record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: ActionView,
		ObjectType: ObjectSuggestion, ObjectID: id, Outcome: out.Status}); err != nil {
		return Suggestion{}, err
	}
	return out, nil
}

// Decide records what the requester did with a ready suggestion: used,
// edited or discarded. Nothing is written anywhere else; the person saves
// the owner's form themselves.
func (s *Service) Decide(ctx context.Context, a authz.Actor, id, decision string) error {
	var action string
	switch decision {
	case DecisionUsed:
		action = ActionUsed
	case DecisionEdited:
		action = ActionEdited
	case DecisionDiscarded:
		action = ActionDiscarded
	default:
		return s.refuse(ctx, a, ObjectSuggestion, "", "", clientErr(phiguard.ErrInvalid))
	}
	row, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	now := s.d.Clock().UTC()
	if row.Status != StatusReady {
		return s.refuse(ctx, a, ObjectSuggestion, id, "", clientErr(phiguard.ErrInvalid))
	}
	if o, err := s.d.Store.Output(ctx, row.TenantID, row.ID); err != nil || !o.ExpiresAt.After(now) {
		return s.refuse(ctx, a, ObjectSuggestion, id, "", clientErr(phiguard.ErrInvalid))
	}
	if err := s.record(ctx, audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: action,
		ObjectType: ObjectSuggestion, ObjectID: id, Outcome: OutcomeAllowed}); err != nil {
		return err
	}
	if err := s.d.Store.Decide(ctx, a.TenantID, id, decision, now); err != nil {
		if errors.Is(err, ErrStoreConflict) {
			return clientErr(phiguard.ErrInvalid)
		}
		return clientErr(phiguard.ErrInternal)
	}
	return nil
}
