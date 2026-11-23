package messaging

import (
	"context"
	"errors"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
)

// The customer side. A Customer comes from the core's customer sign-in on
// the portal listener (not yet on main): these calls trust its TenantID and
// CustomerID and show a customer only their own conversations. Customers
// cannot send or open attachments in v1; a message's attachments show by
// name only.

func customerOK(who Customer) bool {
	return ids.IsUUID(who.TenantID) && refRE.MatchString(who.CustomerID)
}

// customerConv loads a conversation that belongs to who; anything else is
// not found.
func (s *Service) customerConv(ctx context.Context, who Customer, action, convID string) (ConvRow, error) {
	if !customerOK(who) || !ids.IsUUID(convID) {
		return ConvRow{}, ErrNotFound
	}
	c, err := s.d.Store.Get(ctx, who.TenantID, convID)
	if err != nil && !errors.Is(err, ErrStoreNotFound) {
		_ = s.record(ctx, who.TenantID, "", action, ObjectConversation, convID, OutcomeError, sourceCustomer)
		return ConvRow{}, ErrInternal
	}
	if err != nil || c.CustomerID != who.CustomerID {
		if rerr := s.record(ctx, who.TenantID, "", action, ObjectConversation, convID, OutcomeNotFound, sourceCustomer); rerr != nil {
			return ConvRow{}, rerr
		}
		return ConvRow{}, ErrNotFound
	}
	return c, nil
}

// CustomerList returns who's own conversations, newest first.
func (s *Service) CustomerList(ctx context.Context, who Customer) ([]Conversation, error) {
	if !customerOK(who) {
		return nil, ErrNotFound
	}
	rows, err := s.d.Store.List(ctx, who.TenantID, Filter{CustomerID: who.CustomerID})
	if err != nil {
		return nil, ErrInternal
	}
	convIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		convIDs = append(convIDs, r.ID)
	}
	marks, err := s.d.Store.Reads(ctx, who.TenantID, KindCustomer, who.CustomerID, convIDs)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]Conversation, 0, len(rows))
	for _, r := range rows {
		c, err := s.openConv(r)
		if err != nil {
			return nil, err
		}
		c.HasUnread = r.LastStaffSeq > marks[r.ID]
		out = append(out, c)
	}
	if err := s.record(ctx, who.TenantID, "", ActionList, ObjectConversation, "", OutcomeAllowed, sourceCustomer); err != nil {
		return nil, err
	}
	return out, nil
}

// CustomerGet returns one of who's conversations, opened, and marks it read.
func (s *Service) CustomerGet(ctx context.Context, who Customer, convID string) (Conversation, []Message, error) {
	c, err := s.customerConv(ctx, who, ActionView, convID)
	if err != nil {
		return Conversation{}, nil, err
	}
	conv, msgs, err := s.getOpened(ctx, who.TenantID, who.CustomerID, KindCustomer, c, sourceCustomer)
	if err != nil {
		return Conversation{}, nil, err
	}
	if err := s.d.Store.MarkRead(ctx, who.TenantID, c.ID, KindCustomer, who.CustomerID, c.LastSeq, s.d.Clock().UTC()); err != nil {
		return Conversation{}, nil, ErrInternal
	}
	conv.HasUnread = false
	return conv, msgs, nil
}

// CustomerReply adds who's message to one of their open conversations.
func (s *Service) CustomerReply(ctx context.Context, who Customer, convID, body string) (Message, error) {
	c, err := s.customerConv(ctx, who, ActionPost, convID)
	if err != nil {
		return Message{}, err
	}
	if c.Status != StatusOpen {
		_ = s.record(ctx, who.TenantID, "", ActionPost, ObjectConversation, c.ID, OutcomeInvalid, sourceCustomer)
		return Message{}, ErrClosed
	}
	cfg := loadConfig(ctx, s.d.Settings, who.TenantID)
	text, ok := cleanBody(body, cfg.maxBody)
	if !ok {
		_ = s.record(ctx, who.TenantID, "", ActionPost, ObjectConversation, c.ID, OutcomeInvalid, sourceCustomer)
		return Message{}, ErrInvalid
	}
	now := s.d.Clock().UTC()
	m, err := s.newMessage(who.TenantID, c.ID, KindCustomer, who.CustomerID, text, now)
	if err != nil {
		return Message{}, err
	}
	seq, err := s.d.Store.Append(ctx, who.TenantID, c.ID, m, nil, false)
	if errors.Is(err, ErrStoreConflict) {
		_ = s.record(ctx, who.TenantID, "", ActionPost, ObjectConversation, c.ID, OutcomeInvalid, sourceCustomer)
		return Message{}, ErrClosed
	}
	if err != nil {
		_ = s.record(ctx, who.TenantID, "", ActionPost, ObjectConversation, c.ID, OutcomeError, sourceCustomer)
		return Message{}, ErrInternal
	}
	if err := s.record(ctx, who.TenantID, "", ActionPost, ObjectConversation, c.ID, OutcomeAllowed, sourceCustomer); err != nil {
		return Message{}, err
	}
	_ = s.d.Store.MarkRead(ctx, who.TenantID, c.ID, KindCustomer, who.CustomerID, seq, now)
	return Message{ID: m.ID, TenantID: who.TenantID, ConversationID: c.ID, Seq: seq, AuthorKind: KindCustomer,
		AuthorID: who.CustomerID, Body: text, CreatedAt: now}, nil
}

// CustomerStart opens a conversation from who, when the business allows it.
func (s *Service) CustomerStart(ctx context.Context, who Customer, subject, body string) (Conversation, Message, error) {
	fail := func(outcome string, err error) (Conversation, Message, error) {
		if rerr := s.record(ctx, who.TenantID, "", ActionStart, ObjectConversation, "", outcome, sourceCustomer); rerr != nil {
			return Conversation{}, Message{}, rerr
		}
		return Conversation{}, Message{}, err
	}
	if !customerOK(who) {
		return Conversation{}, Message{}, ErrNotFound
	}
	cfg := loadConfig(ctx, s.d.Settings, who.TenantID)
	if !cfg.customerStart {
		return fail(OutcomeDenied, ErrForbidden)
	}
	subj, ok1 := cleanSubject(subject)
	text, ok2 := cleanBody(body, cfg.maxBody)
	if !ok1 || !ok2 {
		return fail(OutcomeInvalid, ErrInvalid)
	}
	now := s.d.Clock().UTC()
	convID, err := s.d.NewID()
	if err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	subjEnc, err := fieldcrypt.Seal(s.d.FieldKey, []byte(subj), SubjectAAD(who.TenantID, convID))
	if err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	m, err := s.newMessage(who.TenantID, convID, KindCustomer, who.CustomerID, text, now)
	if err != nil {
		return fail(OutcomeError, err)
	}
	c := ConvRow{ID: convID, TenantID: who.TenantID, CustomerID: who.CustomerID, SubjectEnc: subjEnc, Status: StatusOpen,
		CreatedByKind: KindCustomer, CreatedBy: who.CustomerID, CreatedAt: now, LastMessageAt: now, Synthetic: s.d.Synthetic}
	if err := s.d.Store.Create(ctx, c, m, nil); err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	if err := s.record(ctx, who.TenantID, "", ActionStart, ObjectConversation, convID, OutcomeAllowed, sourceCustomer); err != nil {
		return Conversation{}, Message{}, err
	}
	_ = s.d.Store.MarkRead(ctx, who.TenantID, convID, KindCustomer, who.CustomerID, 1, now)
	c.LastSeq, c.LastCustomerSeq = 1, 1
	conv, err := s.openConv(c)
	if err != nil {
		return Conversation{}, Message{}, err
	}
	return conv, Message{ID: m.ID, TenantID: who.TenantID, ConversationID: convID, Seq: 1, AuthorKind: KindCustomer,
		AuthorID: who.CustomerID, Body: text, CreatedAt: now}, nil
}
