package messaging

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/uploads"
)

// Policies gives the core's access policy for a staff member (the care
// team included); *pgpolicy.Source is one.
type Policies interface {
	PolicyFor(ctx context.Context, tenantID, userID string) (authz.Policy, error)
}

// Customers answers whether a customer exists and the actor may see them.
// The customers base supplies it (until plan v2 step 3, the client record).
// It answers false, not an error, for a customer that does not exist or that
// the actor may not see.
type Customers interface {
	Visible(ctx context.Context, a authz.Actor, customerID string) (bool, error)
}

// Customer is who a portal call is for: a customer signed in by the core's
// customer sign-in. Customers never get an authz.Actor.
type Customer struct{ TenantID, CustomerID string }

// Deps is what a Service needs. Clock and NewID may be nil.
type Deps struct {
	Store     Store
	Policies  Policies
	Customers Customers
	Writer    *audit.Writer
	Settings  *settings.Settings
	FieldKey  []byte
	// Class is the PHI class of message content for the access policy: P1
	// in the neutral build; the clinical layer passes P2.
	Class phiguard.Class
	// Synthetic is written on every row.
	Synthetic bool
	Clock     func() time.Time
	NewID     func() (string, error)
}

// Service puts the access policy, the field key and the audit chain in
// front of a Store.
type Service struct{ d Deps }

// ErrMissingDependency is returned by New for an incomplete Deps.
var ErrMissingDependency = errors.New("messaging: missing dependency")

// New returns a Service.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Policies == nil || d.Customers == nil || d.Writer == nil || len(d.FieldKey) != 32 ||
		(d.Class != phiguard.P1 && d.Class != phiguard.P2) {
		return nil, ErrMissingDependency
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.NewID == nil {
		d.NewID = ids.NewUUID
	}
	return &Service{d: d}, nil
}

// Audit labels. Rows carry ids and outcomes only.
const (
	ObjectConversation = "messaging_conversation"
	ObjectAttachment   = "messaging_attachment"

	ActionStart  = "messaging.start"
	ActionList   = "messaging.list"
	ActionView   = "messaging.view"
	ActionPost   = "messaging.post"
	ActionRead   = "messaging.read"
	ActionClose  = "messaging.close"
	ActionReopen = "messaging.reopen"
	ActionAttach = "messaging.attach"

	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeNotFound = "not_found"
	OutcomeInvalid  = "invalid"
	OutcomeError    = "error"

	sourceStaff    = "server"
	sourceCustomer = "portal:customer"
)

var (
	refRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	shaRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// StartReq is a new conversation from staff.
type StartReq struct {
	CustomerID  string
	Subject     string
	Body        string
	Attachments []NewAttachment
}

// PostReq is a new message from staff.
type PostReq struct {
	Body        string
	Attachments []NewAttachment
}

// record writes one audit event; its failure is the caller's failure.
func (s *Service) record(ctx context.Context, tenantID, actorID, action, objType, objID, outcome, source string) error {
	if err := s.d.Writer.Record(ctx, audit.Event{TenantID: tenantID, ActorUserID: actorID, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: source}); err != nil {
		return ErrInternal
	}
	return nil
}

// staffOK refuses an actor the policy can never allow.
func staffOK(a authz.Actor) bool {
	return !a.Disabled && ids.IsUUID(a.TenantID) && ids.IsUUID(a.UserID) && !authz.PropertyRole(a.Role)
}

// decide runs the core policy for act on each customer, loading the
// actor's policy once.
func (s *Service) decide(ctx context.Context, a authz.Actor, act authz.Action, customerIDs ...string) (map[string]bool, error) {
	pol, err := s.d.Policies.PolicyFor(ctx, a.TenantID, a.UserID)
	if err != nil {
		return nil, ErrInternal
	}
	out := make(map[string]bool, len(customerIDs))
	for _, c := range customerIDs {
		if _, seen := out[c]; seen {
			continue
		}
		dec := pol.Decide(a, act, authz.Object{TenantID: a.TenantID, Type: ObjectConversation, ClientRef: c}, s.d.Class)
		out[c] = dec.Allowed
	}
	return out, nil
}

// conv loads a conversation and checks act on its customer for a staff
// actor. Denied and not found look the same to the caller; the audit row
// says which.
func (s *Service) conv(ctx context.Context, a authz.Actor, act authz.Action, action, convID string) (ConvRow, error) {
	if !staffOK(a) || !ids.IsUUID(convID) {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, convID, OutcomeDenied, sourceStaff)
		return ConvRow{}, ErrNotFound
	}
	c, err := s.d.Store.Get(ctx, a.TenantID, convID)
	if errors.Is(err, ErrStoreNotFound) {
		if err := s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, convID, OutcomeNotFound, sourceStaff); err != nil {
			return ConvRow{}, err
		}
		return ConvRow{}, ErrNotFound
	}
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, convID, OutcomeError, sourceStaff)
		return ConvRow{}, ErrInternal
	}
	ok, err := s.decide(ctx, a, act, c.CustomerID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, convID, OutcomeError, sourceStaff)
		return ConvRow{}, err
	}
	if !ok[c.CustomerID] {
		if err := s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, convID, OutcomeDenied, sourceStaff); err != nil {
			return ConvRow{}, err
		}
		return ConvRow{}, ErrNotFound
	}
	return c, nil
}

// Text checks.

func cleanSubject(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxSubjectChars {
		return "", false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return v, true
}

func cleanBody(v string, max int) (string, bool) {
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	if v == "" || !utf8.ValidString(v) || utf8.RuneCountInString(v) > max {
		return "", false
	}
	for _, r := range v {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", false
		}
	}
	return v, true
}

func cleanName(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxNameChars || strings.ContainsAny(v, `/\`) {
		return "", false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return v, true
}

func allowedType(t string, types []string) bool {
	for _, x := range types {
		if x == t {
			return true
		}
	}
	return false
}

// sealAttachments checks and seals declared attachments for message msgID.
func (s *Service) sealAttachments(cfg config, tenantID, convID, msgID, by string, at time.Time, in []NewAttachment) ([]AttRow, []UploadRef, bool) {
	if len(in) > MaxAttachments {
		return nil, nil, false
	}
	rows := make([]AttRow, 0, len(in))
	refs := make([]UploadRef, 0, len(in))
	for _, na := range in {
		name, ok := cleanName(na.Name)
		if !ok || !allowedType(na.ContentType, cfg.attachTypes) || na.Size <= 0 || na.Size > cfg.attachMaxBytes || !shaRE.MatchString(na.SHA256) {
			return nil, nil, false
		}
		id, err := s.d.NewID()
		if err != nil {
			return nil, nil, false
		}
		enc, err := fieldcrypt.Seal(s.d.FieldKey, []byte(name), NameAAD(tenantID, id))
		if err != nil {
			return nil, nil, false
		}
		rows = append(rows, AttRow{ID: id, TenantID: tenantID, MessageID: msgID, ConversationID: convID, NameEnc: enc,
			ContentType: na.ContentType, SHA256: na.SHA256, Size: na.Size, Status: AttachmentPending,
			CreatedBy: by, CreatedAt: at, Synthetic: s.d.Synthetic})
		refs = append(refs, UploadRef{AttachmentID: id, Module: Name, Kind: UploadKind, Ref: id})
	}
	return rows, refs, true
}

// newMessage seals a message body.
func (s *Service) newMessage(tenantID, convID, kind, author, body string, at time.Time) (MsgRow, error) {
	id, err := s.d.NewID()
	if err != nil {
		return MsgRow{}, ErrInternal
	}
	enc, err := fieldcrypt.Seal(s.d.FieldKey, []byte(body), BodyAAD(tenantID, convID, id))
	if err != nil {
		return MsgRow{}, ErrInternal
	}
	return MsgRow{ID: id, TenantID: tenantID, ConversationID: convID, AuthorKind: kind, AuthorID: author,
		BodyEnc: enc, CreatedAt: at, Synthetic: s.d.Synthetic}, nil
}

// openConv opens a conversation row's subject.
func (s *Service) openConv(c ConvRow) (Conversation, error) {
	subj, err := fieldcrypt.Open(s.d.FieldKey, c.SubjectEnc, SubjectAAD(c.TenantID, c.ID))
	if err != nil {
		return Conversation{}, ErrInternal
	}
	return Conversation{ID: c.ID, TenantID: c.TenantID, CustomerID: c.CustomerID, Subject: string(subj), Status: c.Status,
		CreatedByKind: c.CreatedByKind, CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt, LastMessageAt: c.LastMessageAt,
		LastSeq: c.LastSeq, ClosedBy: c.ClosedBy, ClosedAt: c.ClosedAt, Synthetic: c.Synthetic}, nil
}

// openMessages opens a conversation's messages and attachments.
func (s *Service) openMessages(tenantID, convID string, rows []MsgRow, atts []AttRow) ([]Message, error) {
	byMsg := map[string][]Attachment{}
	for _, a := range atts {
		name, err := fieldcrypt.Open(s.d.FieldKey, a.NameEnc, NameAAD(tenantID, a.ID))
		if err != nil {
			return nil, ErrInternal
		}
		byMsg[a.MessageID] = append(byMsg[a.MessageID], Attachment{ID: a.ID, MessageID: a.MessageID, Name: string(name),
			ContentType: a.ContentType, Size: a.Size, SHA256: a.SHA256, UploadID: a.UploadID, Status: a.Status})
	}
	out := make([]Message, 0, len(rows))
	for _, m := range rows {
		body, err := fieldcrypt.Open(s.d.FieldKey, m.BodyEnc, BodyAAD(tenantID, convID, m.ID))
		if err != nil {
			return nil, ErrInternal
		}
		out = append(out, Message{ID: m.ID, TenantID: tenantID, ConversationID: convID, Seq: m.Seq, AuthorKind: m.AuthorKind,
			AuthorID: m.AuthorID, Body: string(body), CreatedAt: m.CreatedAt, Attachments: byMsg[m.ID]})
	}
	return out, nil
}

// Start opens a conversation with a customer, with its first message.
func (s *Service) Start(ctx context.Context, a authz.Actor, req StartReq) (Conversation, Message, []UploadRef, error) {
	fail := func(outcome string, err error) (Conversation, Message, []UploadRef, error) {
		if rerr := s.record(ctx, a.TenantID, a.UserID, ActionStart, ObjectConversation, "", outcome, sourceStaff); rerr != nil {
			return Conversation{}, Message{}, nil, rerr
		}
		return Conversation{}, Message{}, nil, err
	}
	if !staffOK(a) || !refRE.MatchString(req.CustomerID) {
		return fail(OutcomeDenied, ErrNotFound)
	}
	cfg := loadConfig(ctx, s.d.Settings, a.TenantID)
	subject, ok1 := cleanSubject(req.Subject)
	body, ok2 := cleanBody(req.Body, cfg.maxBody)
	if !ok1 || !ok2 {
		return fail(OutcomeInvalid, ErrInvalid)
	}
	visible, err := s.d.Customers.Visible(ctx, a, req.CustomerID)
	if err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	allowed, err := s.decide(ctx, a, authz.ActionWrite, req.CustomerID)
	if err != nil {
		return fail(OutcomeError, err)
	}
	if !visible || !allowed[req.CustomerID] {
		return fail(OutcomeDenied, ErrNotFound)
	}
	now := s.d.Clock().UTC()
	convID, err := s.d.NewID()
	if err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	subjEnc, err := fieldcrypt.Seal(s.d.FieldKey, []byte(subject), SubjectAAD(a.TenantID, convID))
	if err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	m, err := s.newMessage(a.TenantID, convID, KindStaff, a.UserID, body, now)
	if err != nil {
		return fail(OutcomeError, err)
	}
	atts, refs, ok := s.sealAttachments(cfg, a.TenantID, convID, m.ID, a.UserID, now, req.Attachments)
	if !ok {
		return fail(OutcomeInvalid, ErrInvalid)
	}
	c := ConvRow{ID: convID, TenantID: a.TenantID, CustomerID: req.CustomerID, SubjectEnc: subjEnc, Status: StatusOpen,
		CreatedByKind: KindStaff, CreatedBy: a.UserID, CreatedAt: now, LastMessageAt: now, Synthetic: s.d.Synthetic}
	if err := s.d.Store.Create(ctx, c, m, atts); err != nil {
		return fail(OutcomeError, ErrInternal)
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionStart, ObjectConversation, convID, OutcomeAllowed, sourceStaff); err != nil {
		return Conversation{}, Message{}, nil, err
	}
	_ = s.d.Store.MarkRead(ctx, a.TenantID, convID, KindStaff, a.UserID, 1, now)
	m.Seq = 1
	c.LastSeq = 1
	conv, _ := s.openConv(c)
	msgs, err := s.openMessages(a.TenantID, convID, []MsgRow{m}, atts)
	if err != nil {
		return Conversation{}, Message{}, nil, err
	}
	return conv, msgs[0], refs, nil
}

// List returns the conversations the actor may read, newest first, each
// with HasUnread for the actor. One audit row records the list.
func (s *Service) List(ctx context.Context, a authz.Actor, f Filter) ([]Conversation, error) {
	if !staffOK(a) || (f.Status != "" && f.Status != StatusOpen && f.Status != StatusClosed) ||
		(f.CustomerID != "" && !refRE.MatchString(f.CustomerID)) {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionList, ObjectConversation, "", OutcomeDenied, sourceStaff)
		return nil, ErrInvalid
	}
	rows, err := s.d.Store.List(ctx, a.TenantID, f)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionList, ObjectConversation, "", OutcomeError, sourceStaff)
		return nil, ErrInternal
	}
	customers := make([]string, 0, len(rows))
	for _, r := range rows {
		customers = append(customers, r.CustomerID)
	}
	allowed, err := s.decide(ctx, a, authz.ActionRead, customers...)
	if err != nil {
		return nil, err
	}
	var keep []ConvRow
	var idsKept []string
	for _, r := range rows {
		if allowed[r.CustomerID] {
			keep = append(keep, r)
			idsKept = append(idsKept, r.ID)
		}
	}
	marks, err := s.d.Store.Reads(ctx, a.TenantID, KindStaff, a.UserID, idsKept)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]Conversation, 0, len(keep))
	for _, r := range keep {
		c, err := s.openConv(r)
		if err != nil {
			return nil, err
		}
		c.HasUnread = r.LastCustomerSeq > marks[r.ID]
		out = append(out, c)
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionList, ObjectConversation, "", OutcomeAllowed, sourceStaff); err != nil {
		return nil, err
	}
	return out, nil
}

// Unread counts the conversations the actor may read that have a customer
// message after the actor's read mark.
func (s *Service) Unread(ctx context.Context, a authz.Actor) (int, error) {
	if !staffOK(a) {
		return 0, ErrNotFound
	}
	rows, err := s.d.Store.List(ctx, a.TenantID, Filter{})
	if err != nil {
		return 0, ErrInternal
	}
	customers := make([]string, 0, len(rows))
	convIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		customers = append(customers, r.CustomerID)
		convIDs = append(convIDs, r.ID)
	}
	allowed, err := s.decide(ctx, a, authz.ActionRead, customers...)
	if err != nil {
		return 0, err
	}
	marks, err := s.d.Store.Reads(ctx, a.TenantID, KindStaff, a.UserID, convIDs)
	if err != nil {
		return 0, ErrInternal
	}
	n := 0
	for _, r := range rows {
		if allowed[r.CustomerID] && r.LastCustomerSeq > marks[r.ID] {
			n++
		}
	}
	return n, nil
}

// Get returns a conversation and its messages, opened. It is audited as
// messaging.view.
func (s *Service) Get(ctx context.Context, a authz.Actor, convID string) (Conversation, []Message, error) {
	c, err := s.conv(ctx, a, authz.ActionRead, ActionView, convID)
	if err != nil {
		return Conversation{}, nil, err
	}
	return s.getOpened(ctx, a.TenantID, a.UserID, KindStaff, c, sourceStaff)
}

func (s *Service) getOpened(ctx context.Context, tenantID, readerID, readerKind string, c ConvRow, source string) (Conversation, []Message, error) {
	rows, atts, err := s.d.Store.Messages(ctx, tenantID, c.ID)
	if err != nil {
		_ = s.record(ctx, tenantID, auditActor(readerKind, readerID), ActionView, ObjectConversation, c.ID, OutcomeError, source)
		return Conversation{}, nil, ErrInternal
	}
	conv, err := s.openConv(c)
	if err != nil {
		return Conversation{}, nil, err
	}
	msgs, err := s.openMessages(tenantID, c.ID, rows, atts)
	if err != nil {
		return Conversation{}, nil, err
	}
	marks, err := s.d.Store.Reads(ctx, tenantID, readerKind, readerID, []string{c.ID})
	if err != nil {
		return Conversation{}, nil, ErrInternal
	}
	other := c.LastCustomerSeq
	if readerKind == KindCustomer {
		other = c.LastStaffSeq
	}
	conv.HasUnread = other > marks[c.ID]
	if err := s.record(ctx, tenantID, auditActor(readerKind, readerID), ActionView, ObjectConversation, c.ID, OutcomeAllowed, source); err != nil {
		return Conversation{}, nil, err
	}
	return conv, msgs, nil
}

// auditActor is the audit row's actor user: a staff member's id; empty for
// a customer, who is named by the object and the source instead.
func auditActor(kind, id string) string {
	if kind == KindStaff {
		return id
	}
	return ""
}

// Post adds a staff message to a conversation, reopening it if closed.
func (s *Service) Post(ctx context.Context, a authz.Actor, convID string, req PostReq) (Message, []UploadRef, error) {
	c, err := s.conv(ctx, a, authz.ActionWrite, ActionPost, convID)
	if err != nil {
		return Message{}, nil, err
	}
	cfg := loadConfig(ctx, s.d.Settings, a.TenantID)
	body, ok := cleanBody(req.Body, cfg.maxBody)
	if !ok {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionPost, ObjectConversation, convID, OutcomeInvalid, sourceStaff)
		return Message{}, nil, ErrInvalid
	}
	now := s.d.Clock().UTC()
	m, err := s.newMessage(a.TenantID, c.ID, KindStaff, a.UserID, body, now)
	if err != nil {
		return Message{}, nil, err
	}
	atts, refs, ok := s.sealAttachments(cfg, a.TenantID, c.ID, m.ID, a.UserID, now, req.Attachments)
	if !ok {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionPost, ObjectConversation, convID, OutcomeInvalid, sourceStaff)
		return Message{}, nil, ErrInvalid
	}
	seq, err := s.d.Store.Append(ctx, a.TenantID, c.ID, m, atts, true)
	if errors.Is(err, ErrStoreConflict) {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionPost, ObjectConversation, convID, OutcomeInvalid, sourceStaff)
		return Message{}, nil, ErrInvalid
	}
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionPost, ObjectConversation, convID, OutcomeError, sourceStaff)
		return Message{}, nil, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, ActionPost, ObjectConversation, convID, OutcomeAllowed, sourceStaff); err != nil {
		return Message{}, nil, err
	}
	_ = s.d.Store.MarkRead(ctx, a.TenantID, c.ID, KindStaff, a.UserID, seq, now)
	m.Seq = seq
	msgs, err := s.openMessages(a.TenantID, c.ID, []MsgRow{m}, atts)
	if err != nil {
		return Message{}, nil, err
	}
	return msgs[0], refs, nil
}

// MarkRead moves the actor's read mark on a conversation forward to seq.
func (s *Service) MarkRead(ctx context.Context, a authz.Actor, convID string, seq int) error {
	c, err := s.conv(ctx, a, authz.ActionRead, ActionRead, convID)
	if err != nil {
		return err
	}
	if seq < 1 || seq > c.LastSeq {
		return ErrInvalid
	}
	if err := s.d.Store.MarkRead(ctx, a.TenantID, c.ID, KindStaff, a.UserID, seq, s.d.Clock().UTC()); err != nil {
		return ErrInternal
	}
	return nil
}

// SetOpen closes (open false) or reopens a conversation.
func (s *Service) SetOpen(ctx context.Context, a authz.Actor, convID string, open bool) error {
	action, status := ActionClose, StatusClosed
	if open {
		action, status = ActionReopen, StatusOpen
	}
	c, err := s.conv(ctx, a, authz.ActionWrite, action, convID)
	if err != nil {
		return err
	}
	if c.Status == status {
		return s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, c.ID, OutcomeAllowed, sourceStaff)
	}
	by := a.UserID
	if open {
		by = ""
	}
	if err := s.d.Store.SetStatus(ctx, a.TenantID, c.ID, status, by, s.d.Clock().UTC()); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, c.ID, OutcomeError, sourceStaff)
		return ErrInternal
	}
	return s.record(ctx, a.TenantID, a.UserID, action, ObjectConversation, c.ID, OutcomeAllowed, sourceStaff)
}

// The upload kind's checks.

// mayUpload lets only the attachment's author send its file, while it is
// pending.
func (s *Service) mayUpload(ctx context.Context, a authz.Actor, ref string) error {
	if !staffOK(a) || !ids.IsUUID(ref) {
		return uploads.ErrForbidden
	}
	att, err := s.d.Store.Attachment(ctx, a.TenantID, ref)
	if err != nil || att.Status != AttachmentPending || att.CreatedBy != a.UserID {
		return uploads.ErrForbidden
	}
	return nil
}

// mayRead lets a staff member who may read the conversation open the file.
func (s *Service) mayRead(ctx context.Context, a authz.Actor, ref string) error {
	if !staffOK(a) || !ids.IsUUID(ref) {
		return uploads.ErrForbidden
	}
	att, err := s.d.Store.Attachment(ctx, a.TenantID, ref)
	if err != nil {
		return uploads.ErrForbidden
	}
	c, err := s.d.Store.Get(ctx, a.TenantID, att.ConversationID)
	if err != nil {
		return uploads.ErrForbidden
	}
	ok, err := s.decide(ctx, a, authz.ActionRead, c.CustomerID)
	if err != nil || !ok[c.CustomerID] {
		return uploads.ErrForbidden
	}
	return nil
}

// attached marks the attachment ready once the core has checked the file
// against what was declared.
func (s *Service) attached(ctx context.Context, a authz.Actor, ref string, f uploads.File) error {
	att, err := s.d.Store.Attachment(ctx, a.TenantID, ref)
	if err != nil || att.Status != AttachmentPending || att.CreatedBy != a.UserID ||
		f.SHA256 != att.SHA256 || f.Size != att.Size || f.ContentType != att.ContentType || !ids.IsUUID(f.ID) {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionAttach, ObjectAttachment, ref, OutcomeDenied, sourceStaff)
		return uploads.ErrForbidden
	}
	if err := s.d.Store.AttachUpload(ctx, a.TenantID, ref, f.ID); err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, ActionAttach, ObjectAttachment, ref, OutcomeError, sourceStaff)
		return uploads.ErrInternal
	}
	return s.record(ctx, a.TenantID, a.UserID, ActionAttach, ObjectAttachment, ref, OutcomeAllowed, sourceStaff)
}
