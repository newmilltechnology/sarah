package messaging

import (
	"context"
	"time"
)

// ConvRow is a conversation as a Store keeps it: the subject sealed.
type ConvRow struct {
	ID, TenantID, CustomerID string
	SubjectEnc               []byte
	Status                   string
	CreatedByKind, CreatedBy string
	CreatedAt, LastMessageAt time.Time
	LastSeq                  int
	LastStaffSeq             int
	LastStaffAt              *time.Time
	LastCustomerSeq          int
	LastAlertSeq             int
	ClosedBy                 string
	ClosedAt                 *time.Time
	Synthetic                bool
}

// MsgRow is a message as a Store keeps it: the body sealed. Seq is set by
// the Store.
type MsgRow struct {
	ID, TenantID, ConversationID string
	Seq                          int
	AuthorKind, AuthorID         string
	BodyEnc                      []byte
	CreatedAt                    time.Time
	Synthetic                    bool
}

// AttRow is an attachment as a Store keeps it: the file name sealed.
type AttRow struct {
	ID, TenantID, MessageID, ConversationID string
	NameEnc                                 []byte
	ContentType, SHA256                     string
	Size                                    int64
	UploadID, Status                        string
	CreatedBy                               string
	CreatedAt                               time.Time
	Synthetic                               bool
}

// Filter narrows a list of conversations.
type Filter struct {
	// Status is "open", "closed" or "" for both.
	Status string
	// CustomerID is one customer's conversations, or "" for all.
	CustomerID string
}

// Store keeps conversations, messages, attachments and read marks per
// tenant. Every call is scoped to tenantID. Implementations must be safe for
// concurrent use. Not-found is ErrStoreNotFound.
type Store interface {
	// Create files a conversation with its first message and attachments.
	// The message's Seq is 1.
	Create(ctx context.Context, c ConvRow, m MsgRow, atts []AttRow) error
	// Append adds a message to conversation convID as the next seq and
	// returns it. It moves last_message_at and the author side's last seq;
	// reopen sets a closed conversation open. It refuses (ErrStoreConflict)
	// when the conversation is closed and reopen is false, or when it holds
	// MaxMessages.
	Append(ctx context.Context, tenantID, convID string, m MsgRow, atts []AttRow, reopen bool) (int, error)
	// Get returns one conversation.
	Get(ctx context.Context, tenantID, convID string) (ConvRow, error)
	// List returns conversations, newest message first, at most MaxList.
	List(ctx context.Context, tenantID string, f Filter) ([]ConvRow, error)
	// Messages returns a conversation's messages in seq order, and their
	// attachments.
	Messages(ctx context.Context, tenantID, convID string) ([]MsgRow, []AttRow, error)
	// SetStatus closes (by, at set) or opens (by empty) a conversation.
	SetStatus(ctx context.Context, tenantID, convID, status, by string, at time.Time) error
	// MarkRead moves a reader's mark forward to seq; never back.
	MarkRead(ctx context.Context, tenantID, convID, readerKind, readerID string, seq int, at time.Time) error
	// Reads returns a reader's marks on the given conversations.
	Reads(ctx context.Context, tenantID, readerKind, readerID string, convIDs []string) (map[string]int, error)
	// Attachment returns one attachment.
	Attachment(ctx context.Context, tenantID, attID string) (AttRow, error)
	// AttachUpload marks a pending attachment ready with its upload id.
	// It refuses (ErrStoreConflict) one that is not pending.
	AttachUpload(ctx context.Context, tenantID, attID, uploadID string) error
	// DueAlerts returns conversations with a staff message not yet alerted
	// whose last staff message is at or before before, at most MaxList.
	DueAlerts(ctx context.Context, tenantID string, before time.Time) ([]ConvRow, error)
	// SetAlerted records that the customer was alerted up to seq. It only
	// moves forward.
	SetAlerted(ctx context.Context, tenantID, convID string, seq int) error
}

// The aad that binds each sealed value to its place.

// SubjectAAD binds a conversation's subject.
func SubjectAAD(tenantID, convID string) []byte {
	return []byte("messaging.subject:" + tenantID + ":" + convID)
}

// BodyAAD binds a message's body.
func BodyAAD(tenantID, convID, msgID string) []byte {
	return []byte("messaging.body:" + tenantID + ":" + convID + ":" + msgID)
}

// NameAAD binds an attachment's file name.
func NameAAD(tenantID, attID string) []byte {
	return []byte("messaging.att_name:" + tenantID + ":" + attID)
}
