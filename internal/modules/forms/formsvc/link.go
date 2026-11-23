package formsvc

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/phiguard"
)

// Portal signing: the portal's link purpose forms.sign. A staff member
// makes a single-use link for a person (the link's subject, a record of
// Config.LinkOwnerType) to one response of theirs (the link's ref). The
// person opens it, passes the portal's checks, fills in the form if it is
// still a draft, and signs. This package never imports the portal: the
// build's wiring turns the portal's link into a Link and maps errors.

// LinkPurpose is the portal link purpose this module registers.
const LinkPurpose = "forms.sign"

// Audit actions of a portal signer, who has no staff user: object type
// LinkPurpose and the link's id, as the portal's own link events.
const (
	ActLinkView = ".view"
	ActLinkSign = ".sign"
)

// ErrLinkClosed is returned when the link was used or closed while the
// person was signing. The wiring maps the portal's refusal to it.
var ErrLinkClosed error = &phiguard.ClientError{Code: phiguard.ErrNotFound}

// Link is an open, verified portal link as this module sees it.
type Link struct {
	ID        string
	TenantID  string
	SubjectID string // a record of Config.LinkOwnerType
	RefID     string // the response
	// BirthDateChecked is true when the person gave the date of birth on
	// file; false when the business has the portal's check off.
	BirthDateChecked bool
}

// Complete is the portal's Opened.Complete: it runs write on its
// transaction, marks the link used and commits, all or nothing.
type Complete func(ctx context.Context, write func(tx pgx.Tx) error) error

func (s *Service) linkEvent(l Link, act, outcome string) audit.Event {
	return audit.Event{TenantID: l.TenantID, Action: LinkPurpose + act, ObjectType: LinkPurpose, ObjectID: l.ID,
		Outcome: outcome, Source: s.c.Source, At: s.now()}
}

func (s *Service) recordLink(ctx context.Context, l Link, act, outcome string) error {
	if !ids.IsUUID(l.TenantID) || !ids.IsUUID(l.ID) {
		return forms.ErrInternal
	}
	if err := s.c.Writer.Record(ctx, s.linkEvent(l, act, outcome)); err != nil {
		return forms.ErrInternal
	}
	return nil
}

// linkResponse loads the response a link names and checks it belongs to the
// link's subject. A response of another record, or any lookup failure, is
// missing.
func (s *Service) linkResponse(ctx context.Context, tenantID, subjectID, refID string) (forms.Response, []byte, error) {
	if s.c.LinkOwnerType == "" || !ids.IsUUID(tenantID) || !ids.IsUUID(refID) || !forms.ValidOwner(s.c.LinkOwnerType, subjectID) {
		return forms.Response{}, nil, forms.ErrMissing
	}
	r, sealed, err := s.c.Store.Response(ctx, tenantID, refID)
	if err != nil {
		return forms.Response{}, nil, storeErr(err)
	}
	if r.OwnerType != s.c.LinkOwnerType || r.OwnerID != subjectID {
		return forms.Response{}, nil, forms.ErrMissing
	}
	return r, sealed, nil
}

// AuthorizeLink is the purpose's Authorize: may a staff member make, list
// or revoke forms.sign links for subjectID (about response refID; "" when
// listing)? Listing needs read on the subject; a link to a response needs
// write on it, as starting or signing one does. Refusals are audited.
func (s *Service) AuthorizeLink(ctx context.Context, a authz.Actor, subjectID, refID string) error {
	if !staff(a) || s.c.LinkOwnerType == "" {
		return s.refuse(ctx, a, ObjectResponse, refID, forms.ErrForbidden)
	}
	if refID == "" {
		if _, err := s.ownerCheck(ctx, a, s.c.LinkOwnerType, subjectID, false, phiguard.P1); err != nil {
			return s.refuse(ctx, a, ObjectResponse, "", err)
		}
		return nil
	}
	r, _, err := s.linkResponse(ctx, a.TenantID, subjectID, refID)
	if err != nil {
		return s.refuse(ctx, a, ObjectResponse, refID, err)
	}
	if _, err := s.ownerCheck(ctx, a, r.OwnerType, r.OwnerID, true, r.Class); err != nil {
		return s.refuse(ctx, a, ObjectResponse, refID, err)
	}
	return nil
}

// CheckLinkRef is the purpose's CheckRef for a new link: the response is
// the subject's, still a draft or submitted, and its version asks for one
// signer.
func (s *Service) CheckLinkRef(ctx context.Context, a authz.Actor, subjectID, refID string) error {
	r, _, err := s.linkResponse(ctx, a.TenantID, subjectID, refID)
	if err != nil {
		return forms.ErrBadRequest
	}
	if r.Status != forms.StatusDraft && r.Status != forms.StatusSubmitted {
		return forms.ErrBadRequest
	}
	v, err := s.c.Store.Version(ctx, a.TenantID, r.VersionID)
	if err != nil {
		return storeErr(err)
	}
	if v.Definition.Signature != forms.SignatureOneSigner {
		return forms.ErrBadRequest
	}
	return nil
}

// LinkView is what the signing page shows.
type LinkView struct {
	Response forms.Response
	Version  forms.Version
	// Answers are the saved answers: a draft's so far, or the submitted ones.
	Answers forms.Answers
	// Fill is true while the response is a draft: the person answers too.
	Fill bool
	// Typed is false when the business takes drawn signatures only, which
	// the portal page cannot take yet.
	Typed       bool
	ConsentText string
}

// linkState loads what a link signs and refuses a response that can no
// longer be signed.
func (s *Service) linkState(ctx context.Context, l Link) (LinkView, error) {
	r, sealed, err := s.linkResponse(ctx, l.TenantID, l.SubjectID, l.RefID)
	if err != nil {
		return LinkView{}, err
	}
	if r.Status != forms.StatusDraft && r.Status != forms.StatusSubmitted {
		return LinkView{}, forms.ErrBadRequest
	}
	v, err := s.c.Store.Version(ctx, l.TenantID, r.VersionID)
	if err != nil {
		return LinkView{}, storeErr(err)
	}
	if v.Definition.Signature != forms.SignatureOneSigner {
		return LinkView{}, forms.ErrBadRequest
	}
	ans, err := s.open(l.TenantID, r.ID, sealed)
	if err != nil {
		return LinkView{}, err
	}
	kinds, err := s.c.Settings.Get(ctx, l.TenantID, forms.SettingSignatureKinds)
	if err != nil {
		return LinkView{}, forms.ErrInternal
	}
	consent, err := s.c.Settings.Get(ctx, l.TenantID, forms.SettingConsentText)
	if err != nil {
		return LinkView{}, forms.ErrInternal
	}
	if consent = strings.TrimSpace(consent); consent == "" {
		consent = forms.DefaultConsentText
	}
	return LinkView{Response: r, Version: v, Answers: ans, Fill: r.Status == forms.StatusDraft,
		Typed: forms.KindAllowed(kinds, forms.MarkTyped), ConsentText: consent}, nil
}

// LinkForm returns what the signing page shows for link l. The read is
// audited against the link; a read that cannot be audited returns nothing.
func (s *Service) LinkForm(ctx context.Context, l Link) (LinkView, error) {
	v, err := s.linkState(ctx, l)
	if err != nil {
		_ = s.recordLink(ctx, l, ActLinkView, OutcomeDenied)
		return LinkView{}, err
	}
	if err := s.recordLink(ctx, l, ActLinkView, OutcomeAllowed); err != nil {
		return LinkView{}, err
	}
	return v, nil
}

// LinkSignInput is what the person gives on the signing page. Answers are
// read only while the response is a draft. Consent must be true.
type LinkSignInput struct {
	Answers forms.Answers
	Mark    forms.Mark
	Consent bool
}

// SignOnLink signs the response of link l for the person who opened it:
// the answers, when it is still a draft, are checked in full and made
// final, then the signature is written, all through complete in the
// portal's transaction that marks the link used, so a link signs once. The
// signature names the link, not a staff user. No PDF is made here: a staff
// member makes it with MakePDF. Answer problems come back as AnswerProblem.
func (s *Service) SignOnLink(ctx context.Context, l Link, in LinkSignInput, complete Complete) (forms.Signature, error) {
	deny := func(outcome string, ret error) (forms.Signature, error) {
		_ = s.recordLink(ctx, l, ActLinkSign, outcome)
		return forms.Signature{}, ret
	}
	if complete == nil || !ids.IsUUID(l.ID) {
		return deny(OutcomeError, forms.ErrInternal)
	}
	view, err := s.linkState(ctx, l)
	if err != nil {
		return deny(OutcomeDenied, err)
	}
	if !in.Consent {
		return deny(OutcomeDenied, forms.ErrBadRequest)
	}
	mark, err := forms.CheckMark(in.Mark)
	if err != nil || mark.Kind != forms.MarkTyped || !view.Typed {
		return deny(OutcomeDenied, forms.ErrBadRequest)
	}
	r, v, ans := view.Response, view.Version, view.Answers
	var answersSealed []byte
	now := s.now()
	if view.Fill {
		clean, err := v.Definition.Validate(in.Answers)
		if err != nil {
			_ = s.recordLink(ctx, l, ActLinkSign, OutcomeDenied)
			return forms.Signature{}, answerErr(err)
		}
		if len(clean) == 0 {
			return deny(OutcomeDenied, forms.ErrBadRequest)
		}
		if answersSealed, err = s.seal(l.TenantID, r.ID, clean); err != nil {
			return deny(OutcomeError, err)
		}
		ans = clean
	}
	sid, err := newID()
	if err != nil {
		return deny(OutcomeError, err)
	}
	identity := forms.IdentityPortalLink
	if l.BirthDateChecked {
		identity = forms.IdentityPortalLinkBirthDate
	}
	sig := forms.Signature{ID: sid, TenantID: l.TenantID, ResponseID: r.ID, Kind: mark.Kind, SignerKind: forms.SignerPortal,
		PortalLinkID: l.ID, IdentityCheck: identity, ConsentText: view.ConsentText, SignedAt: now, Synthetic: s.c.Synthetic}
	sum, err := forms.DocumentSHA256(signedOf(r, v, ans, sig, mark))
	if err != nil {
		return deny(OutcomeError, forms.ErrInternal)
	}
	sig.DocumentSHA256 = sum
	mb, err := mark.Canonical()
	if err != nil {
		return deny(OutcomeError, forms.ErrInternal)
	}
	markSealed, err := fieldcrypt.Seal(s.c.FieldKey, mb, forms.MarkAAD(l.TenantID, sid))
	if err != nil {
		return deny(OutcomeError, forms.ErrInternal)
	}
	in2 := LinkSign{Signature: sig, MarkSealed: markSealed, Events: []audit.Event{s.linkEvent(l, ActLinkSign, OutcomeAllowed)}}
	if view.Fill {
		in2.AnswersSealed, in2.SubmittedAt = answersSealed, now
	}
	err = complete(ctx, func(tx pgx.Tx) error { return s.c.Store.SignInTx(ctx, tx, in2) })
	switch {
	case err == nil:
	case errors.Is(err, ErrLinkClosed):
		return deny(OutcomeDenied, ErrLinkClosed)
	case errors.Is(err, forms.ErrConflict), errors.Is(err, forms.ErrNotFound):
		return deny(OutcomeDenied, forms.ErrBadRequest)
	default:
		return deny(OutcomeError, forms.ErrInternal)
	}
	if s.c.Kick != nil {
		s.c.Kick(l.TenantID)
	}
	return sig, nil
}
