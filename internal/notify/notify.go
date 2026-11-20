// Package notify is the notifications gateway: the only path by which the
// platform sends email or SMS (plan v5, Layer 2).
//
// This package holds the parts that need no database and no network: the
// Message type, the Sender interface, a FakeSender that keeps messages in
// memory, and the reminder templates with their content limits. There is no
// real sender. A real email or SMS vendor touches patient data, so choosing
// one is gate 1 of the project and waits on Nicky's approval by name.
//
// Privacy: a message's address, subject and body are PHI of class P1. They
// never reach a log, an error or ordinary fmt output: Message and Rendered
// print and log ids only, and every error here carries a code, never data.
// Nothing of class P2 or P3 can be placed in a message, at any level.
//
// This package opens no network connection, file or database, and imports no
// package under internal/modules: a shared service never depends on a module.
package notify

import (
	"context"
	"log/slog"

	"newmill-platform/internal/phiguard"
)

// Channel is the way a message is delivered.
type Channel string

const (
	// ChannelEmail is an email message.
	ChannelEmail Channel = "email"
	// ChannelSMS is an SMS text message.
	ChannelSMS Channel = "sms"
)

// Valid reports whether c is one of the known channels.
func (c Channel) Valid() bool {
	return c == ChannelEmail || c == ChannelSMS
}

// Message is one message ready to send.
//
// To, Subject and Body are P1 PHI: never log them and never put them in an
// error. RefID is the id of the record the message is about, such as an
// appointment id, never a name. Subject is empty for SMS.
type Message struct {
	TenantID   string
	Channel    Channel
	To         string
	TemplateID string
	RefID      string
	Subject    string
	Body       string
}

// String shows the ids of m only, never To, Subject or Body.
func (m Message) String() string {
	return "notify.Message{tenant_id=" + m.TenantID + " channel=" + string(m.Channel) +
		" template_id=" + m.TemplateID + " ref_id=" + m.RefID + "}"
}

// GoString is String, so %#v shows no PHI either.
func (m Message) GoString() string { return m.String() }

// LogValue logs the ids of m only.
func (m Message) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("tenant_id", m.TenantID),
		slog.String("channel", string(m.Channel)),
		slog.String("template_id", m.TemplateID),
		slog.String("ref_id", m.RefID),
	)
}

// Receipt is what a Sender returns for a message it accepted.
type Receipt struct {
	ProviderMessageID string
}

// Sender delivers one message. Every implementation refuses a message it
// cannot send with one of this package's errors, never with an error that
// carries the message's content.
type Sender interface {
	Send(ctx context.Context, m Message) (Receipt, error)
}

// Errors returned by a Sender. Each is a *phiguard.ClientError whose text is
// its code only.
var (
	// ErrInvalidMessage means a required field is missing or malformed.
	ErrInvalidMessage error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrNotSynthetic means the address is not in a reserved test range.
	ErrNotSynthetic error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrSendFailed means the sender could not deliver the message.
	ErrSendFailed error = &phiguard.ClientError{Code: phiguard.ErrInternal}
)
