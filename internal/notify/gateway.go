package notify

import (
	"context"
	"errors"
	"sync"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Contacts finds where a client may be reached. The Client Record module
// implements it; the gateway never reads client tables itself. The address
// returned is P1 PHI: the gateway holds it only for the one send.
type Contacts interface {
	// Address returns the client's address on channel c, or ErrNoAddress
	// when the client has none or has not agreed to that channel.
	Address(ctx context.Context, tenantID, clientRef string, c Channel) (string, error)
}

// ContentLevels reports a clinic's notification_content switch. A
// HIPAA-covered clinic is always Full: the switches package refuses to lower
// it.
type ContentLevels interface {
	Level(ctx context.Context, tenantID string) (switches.Level, error)
}

// SendLog makes each reminder go out once. Claim reserves a key before the
// send and reports false when the key was already claimed, unless the last
// outcome for it was failed, which may be tried again; Finish records the
// outcome. A key is the reminder's key from the planner, never content.
type SendLog interface {
	Claim(ctx context.Context, tenantID, key string) (bool, error)
	Finish(ctx context.Context, tenantID, key string, outcome Outcome, providerMessageID string) error
}

// Outcome is what happened to one request.
type Outcome string

const (
	// OutcomeSent means the sender accepted the message.
	OutcomeSent Outcome = "sent"
	// OutcomeDuplicate means the key was already claimed; nothing was sent.
	OutcomeDuplicate Outcome = "duplicate"
	// OutcomeNoAddress means the client has no address on the channel.
	OutcomeNoAddress Outcome = "no_address"
	// OutcomeRefused means the template or the sender refused the message.
	OutcomeRefused Outcome = "refused"
	// OutcomeFailed means the sender failed.
	OutcomeFailed Outcome = "failed"
)

// Audit labels written by the gateway. The event carries ids only: the
// object is the record the message is about, never the address or text.
const (
	AuditActionSend = "notify.send"
	auditSource     = "notify"
)

// ErrNoAddress is returned by Contacts when there is no address to use.
var ErrNoAddress error = &phiguard.ClientError{Code: phiguard.ErrNotFound}

// Request asks the gateway to send one templated message about one record.
//
// RefType and RefID name the record (for a reminder, "appointment" and its
// id). Key is the planner's reminder key. Vars fill the template; at the Full
// level the gateway leaves out clinician_name itself, so a caller need not
// know the clinic's level.
type Request struct {
	TenantID   string
	TemplateID TemplateID
	Channel    Channel
	ClientRef  string
	RefType    string
	RefID      string
	Key        string
	Vars       map[string]string
}

// Gateway fills, sends and audits messages. It is the only path to a Sender.
type Gateway struct {
	sender   Sender
	contacts Contacts
	levels   ContentLevels
	log      SendLog
	audit    *audit.Writer
}

// ErrMissingDependency is returned by NewGateway when a dependency is nil.
var ErrMissingDependency = errors.New("notify: missing dependency")

// NewGateway returns a Gateway. Every argument is required.
func NewGateway(s Sender, c Contacts, l ContentLevels, log SendLog, w *audit.Writer) (*Gateway, error) {
	if s == nil || c == nil || l == nil || log == nil || w == nil {
		return nil, ErrMissingDependency
	}
	return &Gateway{sender: s, contacts: c, levels: l, log: log, audit: w}, nil
}

// Send fills req's template at the clinic's content level, looks up the
// address, sends through the Sender, records the outcome in the SendLog and
// writes one audit event. A key already claimed returns OutcomeDuplicate and
// does nothing else.
//
// The returned error is nil for every outcome the gateway handled, including
// a refused or failed send, which the Outcome reports. It is a client error
// with a code only when the request is malformed (invalid) or a dependency
// failed (internal).
func (g *Gateway) Send(ctx context.Context, req Request) (Outcome, error) {
	if req.TenantID == "" || req.ClientRef == "" || req.RefType == "" || req.RefID == "" ||
		req.Key == "" || req.TemplateID == "" || !req.Channel.Valid() {
		return "", ErrInvalidMessage
	}
	claimed, err := g.log.Claim(ctx, req.TenantID, req.Key)
	if err != nil {
		return "", internal()
	}
	if !claimed {
		return OutcomeDuplicate, nil
	}

	outcome, providerID := g.deliver(ctx, req)

	if err := g.log.Finish(ctx, req.TenantID, req.Key, outcome, providerID); err != nil {
		return outcome, internal()
	}
	ev := audit.Event{
		TenantID:   req.TenantID,
		Action:     AuditActionSend,
		ObjectType: req.RefType,
		ObjectID:   req.RefID,
		Outcome:    string(outcome),
		Source:     auditSource,
	}
	if err := g.audit.Record(ctx, ev); err != nil {
		return outcome, internal()
	}
	return outcome, nil
}

// deliver does the fill, lookup and send, and says what happened.
func (g *Gateway) deliver(ctx context.Context, req Request) (Outcome, string) {
	level, err := g.levels.Level(ctx, req.TenantID)
	if err != nil {
		return OutcomeFailed, ""
	}
	// Lower may name the clinician; without a name it falls back to the
	// Full text rather than refusing the reminder.
	if level == switches.Lower && req.Vars[VarClinicianName] == "" {
		level = switches.Full
	}
	vars := make(map[string]string, len(req.Vars))
	for k, v := range req.Vars {
		if level == switches.Full && k == VarClinicianName {
			continue
		}
		vars[k] = v
	}
	r, err := Fill(req.TemplateID, req.Channel, level, vars)
	if err != nil {
		return OutcomeRefused, ""
	}
	to, err := g.contacts.Address(ctx, req.TenantID, req.ClientRef, req.Channel)
	if errors.Is(err, ErrNoAddress) {
		return OutcomeNoAddress, ""
	}
	if err != nil {
		return OutcomeFailed, ""
	}
	receipt, err := g.sender.Send(ctx, Message{
		TenantID:   req.TenantID,
		Channel:    req.Channel,
		To:         to,
		TemplateID: string(req.TemplateID),
		RefID:      req.RefID,
		Subject:    r.Subject,
		Body:       r.Body,
	})
	switch {
	case err == nil:
		return OutcomeSent, receipt.ProviderMessageID
	case errors.Is(err, ErrInvalidMessage), errors.Is(err, ErrNotSynthetic):
		return OutcomeRefused, ""
	default:
		return OutcomeFailed, ""
	}
}

func internal() error { return &phiguard.ClientError{Code: phiguard.ErrInternal} }

// MemorySendLog is a SendLog in memory, for tests and until the database
// table lands. It is safe for concurrent use.
type MemorySendLog struct {
	mu      sync.Mutex
	entries map[string]SendLogEntry
}

// SendLogEntry is one key's record in a MemorySendLog.
type SendLogEntry struct {
	Outcome           Outcome
	ProviderMessageID string
	Finished          bool
}

// NewMemorySendLog returns an empty MemorySendLog.
func NewMemorySendLog() *MemorySendLog {
	return &MemorySendLog{entries: map[string]SendLogEntry{}}
}

func logKey(tenantID, key string) string { return tenantID + "|" + key }

// Claim implements SendLog.
func (l *MemorySendLog) Claim(ctx context.Context, tenantID, key string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := logKey(tenantID, key)
	if e, ok := l.entries[k]; ok && !(e.Finished && e.Outcome == OutcomeFailed) {
		return false, nil
	}
	l.entries[k] = SendLogEntry{}
	return true, nil
}

// Finish implements SendLog.
func (l *MemorySendLog) Finish(ctx context.Context, tenantID, key string, outcome Outcome, providerMessageID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries[logKey(tenantID, key)] = SendLogEntry{Outcome: outcome, ProviderMessageID: providerMessageID, Finished: true}
	return nil
}

// Entry returns the record of key, for tests.
func (l *MemorySendLog) Entry(tenantID, key string) (SendLogEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[logKey(tenantID, key)]
	return e, ok
}
