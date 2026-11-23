// Package messaging is the neutral secure messaging module (plan v2, base
// module): two-way messages between a business's staff and its customers.
// Staff use the window; customers use the portal once the core has a
// customer sign-in. Nothing here names an industry: the clinical layer gives
// its own words, its own alert wording and its own PHI class.
//
// A conversation is with one customer and has a subject; a message is one
// entry in it, from staff or from the customer; an attachment is a file on a
// message, sent through the core's upload path; a read mark is how far a
// reader has read.
//
// Every subject, body and attachment file name is sealed with the field key
// (internal/fieldcrypt), bound by its aad to its tenant and record, before it
// reaches a Store; no Store ever sees one in clear. None of them reaches a
// log, an audit row or an error: the types here print ids only, and every
// error a caller sees is a phiguard code.
//
// Alerts to a customer go through the notifications gateway with minimum
// content: they say there is a new message and who it is from, never what it
// says.
package messaging

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"newmill-platform/internal/phiguard"
)

// Name is the module's name, its audit source prefix and its upload module.
const Name = "messaging"

// Who wrote a message or holds a read mark.
const (
	KindStaff    = "staff"
	KindCustomer = "customer"
)

// Conversation statuses.
const (
	StatusOpen   = "open"
	StatusClosed = "closed"
)

// Attachment statuses.
const (
	AttachmentPending = "pending"
	AttachmentReady   = "ready"
)

// Limits that are not settings.
const (
	// MaxSubjectChars is the longest subject.
	MaxSubjectChars = 200
	// MaxNameChars is the longest attachment file name.
	MaxNameChars = 200
	// MaxAttachments is the most attachments on one message.
	MaxAttachments = 5
	// MaxList is the most conversations one list returns.
	MaxList = 200
	// MaxMessages is the most messages one conversation may hold.
	MaxMessages = 2000
)

// Conversation is a conversation as a caller sees it, opened.
type Conversation struct {
	ID            string
	TenantID      string
	CustomerID    string
	Subject       string
	Status        string
	CreatedByKind string
	CreatedBy     string
	CreatedAt     time.Time
	LastMessageAt time.Time
	LastSeq       int
	// HasUnread is true when the other side wrote after the caller's read
	// mark; set by List and Get.
	HasUnread bool
	ClosedBy  string
	ClosedAt  *time.Time
	Synthetic bool
}

// String shows ids only.
func (c Conversation) String() string {
	return fmt.Sprintf("messaging.Conversation{ID:%s, TenantID:%s}", c.ID, c.TenantID)
}

// GoString shows ids only.
func (c Conversation) GoString() string { return c.String() }

// LogValue logs ids only.
func (c Conversation) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", c.ID), slog.String("tenant_id", c.TenantID))
}

// Message is one message as a caller sees it, opened.
type Message struct {
	ID             string
	TenantID       string
	ConversationID string
	Seq            int
	AuthorKind     string
	AuthorID       string
	Body           string
	CreatedAt      time.Time
	Attachments    []Attachment
}

// String shows ids only.
func (m Message) String() string {
	return fmt.Sprintf("messaging.Message{ID:%s, ConversationID:%s}", m.ID, m.ConversationID)
}

// GoString shows ids only.
func (m Message) GoString() string { return m.String() }

// LogValue logs ids only.
func (m Message) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", m.ID), slog.String("conversation_id", m.ConversationID))
}

// Attachment is a file on a message, as a caller sees it.
type Attachment struct {
	ID          string
	MessageID   string
	Name        string
	ContentType string
	Size        int64
	SHA256      string
	UploadID    string
	Status      string
}

// String shows ids only.
func (a Attachment) String() string { return "messaging.Attachment{ID:" + a.ID + "}" }

// GoString shows ids only.
func (a Attachment) GoString() string { return a.String() }

// LogValue logs ids only.
func (a Attachment) LogValue() slog.Value { return slog.GroupValue(slog.String("id", a.ID)) }

// NewAttachment is what a sender declares about a file before sending it.
type NewAttachment struct {
	Name        string
	ContentType string
	Size        int64
	SHA256      string
}

// UploadRef tells the sender where to send one declared file: the core's
// upload routes, with this module, kind and ref.
type UploadRef struct {
	AttachmentID string
	Module       string
	Kind         string
	Ref          string
}

// UploadKind is the core upload kind attachments use.
const UploadKind = "attachment"

// Errors a caller sees. Each is a *phiguard.ClientError: its text is a code.
var (
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	// ErrClosed is returned when a customer writes to a closed
	// conversation. Its code is invalid.
	ErrClosed error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
)

// Store errors. Their text never carries a value.
var (
	ErrStoreNotFound = errors.New("messaging: not found")
	ErrStoreConflict = errors.New("messaging: conflict")
)
