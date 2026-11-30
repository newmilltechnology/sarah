package portal

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// purposeFor is the purpose of links with key: the registered one.
func (s *Service) purposeFor(key string) (Purpose, bool) {
	if p, ok := s.purposes.Lookup(key); ok {
		return p, true
	}
	return Purpose{}, false
}

// linkObject is the audit object type of an event about link l: its
// purpose key (forms.sign, ...), so the chain says what kind of link
// was touched. A link whose purpose is not a valid key keeps ObjectLink.
// Events before a link is known (an unknown token, a refused make) carry
// ObjectLink too.
func linkObject(l Link) string {
	if ValidPurposeKey(l.Purpose) {
		return l.Purpose
	}
	return ObjectLink
}

// staffBaseline is what the portal asks of every staff actor on a link
// route before any purpose decides: not disabled, MFA-verified, uuid tenant
// and user ids.
func staffBaseline(a authz.Actor) bool {
	return !a.Disabled && a.MFAVerified && ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID)
}

// authorizeLink runs the portal's baseline, then purpose p's Authorize, and
// audits a refusal or failure under action. It returns nil when the actor
// may go on.
func (s *Service) authorizeLink(ctx context.Context, a authz.Actor, p Purpose, subjectID, refID, action, objectType, objectID string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrForbidden
	}
	deny := func(outcome string, ret error) error {
		_ = s.record(ctx, event(a.TenantID, a.UserID, action, objectType, objectID, outcome))
		return ret
	}
	if !staffBaseline(a) || p.Authorize == nil {
		return deny(OutcomeDenied, ErrForbidden)
	}
	switch err := p.Authorize(ctx, a, subjectID, refID); err {
	case nil:
		return nil
	case ErrForbidden, ErrMissing, ErrBadRequest:
		return deny(OutcomeDenied, err)
	default:
		return deny(OutcomeError, ErrInternal)
	}
}

// MakeLinkFor makes a single-use link of purpose p for subjectID about
// refID ("" for none) and returns its token, once, with the link. The token
// is never stored or shown again; a lost token means a new link. Only an
// actor who passes the portal's baseline and p.Authorize makes one, and only
// for a subject and ref p.CheckRef accepts. A lifetime of zero is the
// clinic's setting (portal.link_lifetime_days), cut to p's MaxLifetime; a
// lifetime given may not exceed it. The link copies p's verifier.
func (s *Service) MakeLinkFor(ctx context.Context, a authz.Actor, p Purpose, subjectID, refID string, lifetime time.Duration) (string, Link, error) {
	linkID, err := ids.NewUUID()
	if err != nil {
		return "", Link{}, ErrInternal
	}
	if !ValidPurposeKey(p.Key) || p.Authorize == nil || p.CheckRef == nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, OutcomeDenied))
		return "", Link{}, ErrBadRequest
	}
	if err := s.authorizeLink(ctx, a, p, subjectID, refID, AuditLinkMade, ObjectLink, linkID); err != nil {
		return "", Link{}, err
	}
	deny := func(outcome string, ret error) (string, Link, error) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, ObjectLink, linkID, outcome))
		return "", Link{}, ret
	}
	max := p.MaxLifetime
	if max <= 0 || max > MaxLinkLifetime {
		max = MaxLinkLifetime
	}
	if lifetime == 0 {
		if lifetime, err = s.linkLifetime(ctx, a.TenantID); err != nil {
			return deny(OutcomeError, ErrInternal)
		}
		if lifetime > max {
			lifetime = max
		}
	}
	if lifetime <= 0 || lifetime > max {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	if err := p.CheckRef(ctx, a, subjectID, refID); err != nil {
		switch err {
		case ErrBadRequest, ErrMissing, ErrForbidden:
			return deny(OutcomeDenied, err)
		default:
			return deny(OutcomeError, ErrInternal)
		}
	}
	token, hash, err := NewToken()
	if err != nil {
		return "", Link{}, ErrInternal
	}
	now := s.clock()
	l, err := CheckLink(Link{
		ID: linkID, TenantID: a.TenantID, SubjectID: subjectID, RefID: refID, Purpose: p.Key, Verify: p.Verify,
		TokenHash: hash, CreatedBy: a.UserID, CreatedAt: now, ExpiresAt: now.Add(lifetime), Synthetic: true,
	})
	if err != nil {
		return deny(OutcomeDenied, ErrBadRequest)
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkMade, p.Key, linkID, OutcomeAllowed)); err != nil {
		return "", Link{}, err
	}
	if err := s.store.InsertLink(ctx, l); err != nil {
		if errors.Is(err, ErrNotFound) {
			return deny(OutcomeDenied, ErrBadRequest)
		}
		return deny(OutcomeError, ErrInternal)
	}
	l.TokenHash = nil
	return token, l, nil
}

// open finds the clinic's link for token and refuses one that cannot be
// used, auditing the real reason. Every refusal is ErrLinkRefused.
func (s *Service) open(ctx context.Context, tenantID, token string, now time.Time) (Link, error) {
	if !ids.IsUUID(tenantID) {
		return Link{}, ErrLinkRefused
	}
	if !s.Enabled(ctx, tenantID) {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonPortalOff))
		return Link{}, ErrLinkRefused
	}
	hash, ok := HashToken(token)
	if !ok {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonNotFound))
		return Link{}, ErrLinkRefused
	}
	l, err := s.store.LinkByTokenHash(ctx, tenantID, hash)
	if errors.Is(err, ErrNotFound) {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", ReasonNotFound))
		return Link{}, ErrLinkRefused
	}
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, ObjectLink, "", OutcomeError))
		return Link{}, ErrInternal
	}
	if reason := l.State(now); reason != ReasonOK {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, reason))
		return Link{}, ErrLinkRefused
	}
	l.TokenHash = nil
	return l, nil
}

// Check reports whether token opens a usable link of the clinic now: found,
// not expired, not used, not locked, not revoked. Every failure is
// ErrLinkRefused; the audit chain records which. A link that passes is not
// audited here: the verifier audits every try.
func (s *Service) Check(ctx context.Context, tenantID, token string) (Link, error) {
	return s.open(ctx, tenantID, token, s.clock())
}

// CheckBirthDate checks token as Check does, then the date of birth the
// client gave against the one on file, by year, month and day, as
// VerifyBirthDate does.
func (s *Service) CheckBirthDate(ctx context.Context, tenantID, token string, birthDate time.Time) (Link, error) {
	return s.checkBirthDate(ctx, tenantID, token, birthDate, s.clock())
}

func (s *Service) checkBirthDate(ctx context.Context, tenantID, token string, birthDate, now time.Time) (Link, error) {
	l, err := s.open(ctx, tenantID, token, now)
	if err != nil {
		return Link{}, err
	}
	return s.verifyBirthDate(ctx, l, birthDate, now)
}

// NeedsBirthDate reports whether link l asks for a date of birth before it
// opens: its verifier is VerifyBirthDate and the clinic has
// portal.birthdate_check on.
func (s *Service) NeedsBirthDate(ctx context.Context, l Link) bool {
	return l.Verify == VerifyBirthDate && s.BirthDateCheckOn(ctx, l.TenantID)
}

// VerifyBirthDate checks the date of birth a person gave for link l, which
// Check returned, against the one on file for its subject, by year, month
// and day. A link whose verifier is not VerifyBirthDate is refused. With
// portal.birthdate_check off the link passes, audited as such. A wrong date
// counts against the link, and the try that reaches the limit locks it.
// Every try is audited; every refusal is ErrLinkRefused.
func (s *Service) VerifyBirthDate(ctx context.Context, l Link, birthDate time.Time) (Link, error) {
	return s.verifyBirthDate(ctx, l, birthDate, s.clock())
}

func (s *Service) verifyBirthDate(ctx context.Context, l Link, birthDate, now time.Time) (Link, error) {
	tenantID := l.TenantID
	if l.Verify != VerifyBirthDate {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, OutcomeDenied))
		return Link{}, ErrLinkRefused
	}
	if !s.BirthDateCheckOn(ctx, tenantID) {
		if err := s.NoteCheckOff(ctx, l); err != nil {
			return Link{}, err
		}
		return l, nil
	}
	match, err := s.births.VerifyBirthDate(ctx, tenantID, l.SubjectID, birthDate)
	if errors.Is(err, ErrNoBirthDate) {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, ReasonNoBirthDate))
		return Link{}, ErrLinkRefused
	}
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	if match {
		if err := s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, ReasonOK)); err != nil {
			return Link{}, err
		}
		return l, nil
	}
	lockAt, err := s.lockAfter(ctx, tenantID)
	if err != nil {
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	_, locked, err := s.store.RecordFailedCheck(ctx, tenantID, l.ID, now, lockAt)
	switch {
	case errors.Is(err, ErrLinkUnusable), errors.Is(err, ErrNotFound):
		// Another try used or locked the link since it was read.
	case err != nil:
		_ = s.record(ctx, event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, OutcomeError))
		return Link{}, ErrInternal
	}
	events := []audit.Event{event(tenantID, "", AuditLinkCheck, linkObject(l), l.ID, ReasonWrongBirthDate)}
	if locked {
		events = append(events, event(tenantID, "", AuditLinkLocked, linkObject(l), l.ID, OutcomeAllowed))
	}
	_ = s.record(ctx, events...)
	return Link{}, ErrLinkRefused
}

// NoteCheckOff audits that link l is passing without a date of birth
// because the clinic has portal.birthdate_check off.
func (s *Service) NoteCheckOff(ctx context.Context, l Link) error {
	return s.record(ctx, event(l.TenantID, "", AuditLinkCheck, linkObject(l), l.ID, ReasonCheckOff))
}

// NoteUnknownPurpose audits that link l was refused because its purpose is
// not registered in this build.
func (s *Service) NoteUnknownPurpose(ctx context.Context, l Link) {
	_ = s.record(ctx, event(l.TenantID, "", AuditLinkCheck, linkObject(l), l.ID, ReasonUnknownPurpose))
}

// Complete finishes link l, all or nothing: in one transaction with the
// tenant set, the link is checked still open and marked used, write runs
// on the same transaction, portal_link.used is audited, and only then does
// it commit. A link that is no longer open is ErrLinkRefused and write does
// not run. A failing write leaves the link open and its error is returned
// as is; a failing audit or commit is ErrInternal. This is Opened.Complete.
func (s *Service) Complete(ctx context.Context, l Link, write func(tx pgx.Tx) error) error {
	if write == nil || !ids.IsUUID(l.TenantID) || !ids.IsUUID(l.ID) {
		return ErrInternal
	}
	var writeErr error
	err := s.store.CompleteLink(ctx, l.TenantID, l.ID, s.clock(), func(ctx context.Context, tx pgx.Tx) error {
		if err := write(tx); err != nil {
			writeErr = err
			return err
		}
		return s.record(ctx, event(l.TenantID, "", AuditLinkUsed, linkObject(l), l.ID, OutcomeAllowed))
	})
	switch {
	case err == nil:
		return nil
	case writeErr != nil:
		return writeErr
	case errors.Is(err, ErrLinkUnusable), errors.Is(err, ErrNotFound):
		_ = s.record(ctx, event(l.TenantID, "", AuditLinkUsed, linkObject(l), l.ID, ReasonUsed))
		return ErrLinkRefused
	default:
		_ = s.record(ctx, event(l.TenantID, "", AuditLinkUsed, linkObject(l), l.ID, OutcomeError))
		return ErrInternal
	}
}

// RevokeLink revokes the clinic's link linkID. Only an actor who passes the
// portal's baseline and the link's purpose's Authorize for its subject and
// ref revokes it; a link whose purpose this build does not register cannot
// be revoked.
func (s *Service) RevokeLink(ctx context.Context, a authz.Actor, linkID string) error {
	if !ids.IsUUID(a.TenantID) {
		return ErrForbidden
	}
	l, err := s.store.LinkByID(ctx, a.TenantID, linkID)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, ObjectLink, "", OutcomeNotFound))
		return ErrMissing
	}
	if err != nil {
		return ErrInternal
	}
	p, ok := s.purposeFor(l.Purpose)
	if !ok {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, linkObject(l), l.ID, OutcomeDenied))
		return ErrForbidden
	}
	if err := s.authorizeLink(ctx, a, p, l.SubjectID, l.RefID, AuditLinkRevoked, linkObject(l), l.ID); err != nil {
		return err
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, linkObject(l), l.ID, OutcomeAllowed)); err != nil {
		return err
	}
	if err := s.store.RevokeLink(ctx, a.TenantID, l.ID, s.clock()); err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkRevoked, linkObject(l), l.ID, OutcomeError))
		return ErrInternal
	}
	return nil
}

// LinkStatus is what staff see of a link: never its token or hash.
type LinkStatus struct {
	ID        string
	Purpose   string
	SubjectID string
	RefID     string
	CreatedAt time.Time
	ExpiresAt time.Time
	// State is ReasonOK ("allowed") for an open link, else why it cannot
	// be used: used, locked, revoked or expired.
	State string
}

// Links lists the clinic's links of every purpose for clientID, oldest
// first, to an actor the gate allows OpRevokeLink for that client. The list
// is audited.
func (s *Service) Links(ctx context.Context, a authz.Actor, clientID string) ([]LinkStatus, error) {
	return s.LinksFor(ctx, a, clientID, nil)
}

// LinksFor lists the clinic's links for subjectID, oldest first, status
// only. With p nil it lists every purpose, to an actor the gate allows
// OpRevokeLink for that subject; with p, only p's links, to an actor who
// passes the portal's baseline and p.Authorize (refID ""). The list is
// audited.
func (s *Service) LinksFor(ctx context.Context, a authz.Actor, subjectID string, p *Purpose) ([]LinkStatus, error) {
	if !ids.IsUUID(a.TenantID) {
		return nil, ErrForbidden
	}
	if !ids.IsUUID(subjectID) || (p != nil && !ValidPurposeKey(p.Key)) {
		return nil, ErrBadRequest
	}
	purpose := ""
	if p == nil {
		if err := s.gateStaff(ctx, a, OpRevokeLink, subjectID, AuditLinkList, ObjectLink, ""); err != nil {
			return nil, err
		}
	} else {
		if err := s.authorizeLink(ctx, a, *p, subjectID, "", AuditLinkList, ObjectLink, ""); err != nil {
			return nil, err
		}
		purpose = p.Key
	}
	links, err := s.store.LinksForSubject(ctx, a.TenantID, subjectID)
	if err != nil {
		_ = s.record(ctx, event(a.TenantID, a.UserID, AuditLinkList, ObjectLink, "", OutcomeError))
		return nil, ErrInternal
	}
	if err := s.record(ctx, event(a.TenantID, a.UserID, AuditLinkList, ObjectLink, "", OutcomeAllowed)); err != nil {
		return nil, err
	}
	now := s.clock()
	out := make([]LinkStatus, 0, len(links))
	for _, l := range links {
		if purpose != "" && l.Purpose != purpose {
			continue
		}
		out = append(out, LinkStatus{ID: l.ID, Purpose: l.Purpose, SubjectID: l.SubjectID, RefID: l.RefID,
			CreatedAt: l.CreatedAt, ExpiresAt: l.ExpiresAt, State: l.State(now)})
	}
	return out, nil
}
