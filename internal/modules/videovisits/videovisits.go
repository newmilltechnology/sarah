// Package video visits holds the types and rules of video visits: a Visit is
// one video visit for one scheduled appointment, between its host and
// its guest.
//
// Privacy: this package never stores a guest name, a contact detail, chat
// text, audio, video, an image, a transcript or clinical text. An appointment
// and a host are referred to by id only. Nothing is ever recorded.
//
// Video goes peer to peer between the two ends (Nicky's pick, Work Order
// 000201 D2). This package reaches a video service only through Provider, and
// hands it ids, never anything about a person.
//
// Times are UTC. There is no database and no network access in this package.
package videovisits

import (
	"fmt"
	"log/slog"
	"time"
)

// Visit is one video visit for one appointment.
type Visit struct {
	ID            string // uuid
	TenantID      string // uuid
	AppointmentID string // uuid of the Scheduling appointment, by value only
	HostID        string // uuid
	Provider      string // the Provider's Name, such as "p2p" or "fake"
	ProviderRoom  string // opaque id the provider returned; never logged
	Status        Status
	OpenedAt      *time.Time
	EndedAt       *time.Time
	Synthetic     bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// String shows only the visit's ids, status and provider name.
func (v Visit) String() string {
	return fmt.Sprintf("videovisits.Visit{ID:%s TenantID:%s Status:%s Provider:%s}", v.ID, v.TenantID, v.Status, v.Provider)
}

// GoString is String, so %#v shows no more.
func (v Visit) GoString() string { return v.String() }

// LogValue keeps ProviderRoom and every time out of logs.
func (v Visit) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", v.ID),
		slog.String("tenant_id", v.TenantID),
		slog.String("status", string(v.Status)),
		slog.String("provider", v.Provider),
	)
}

// Role is who a join token is for.
type Role string

// The two roles a visit has.
const (
	HostRole  Role = "host"
	GuestRole Role = "guest"
)

// JoinToken is one single-use link into a visit. Hash is the SHA-256 of the
// secret; the secret itself is never stored, logged or audited.
type JoinToken struct {
	ID        string // uuid
	TenantID  string // uuid
	VisitID   string // uuid
	Role      Role
	Hash      [32]byte
	ExpiresAt time.Time
	UsedAt    *time.Time
	Synthetic bool
}

// String shows only the token's ids and role, never its hash.
func (t JoinToken) String() string {
	return fmt.Sprintf("videovisits.JoinToken{ID:%s TenantID:%s VisitID:%s Role:%s}", t.ID, t.TenantID, t.VisitID, t.Role)
}

// GoString is String, so %#v shows no more.
func (t JoinToken) GoString() string { return t.String() }

// Format makes every verb, %+v included, print String.
func (t JoinToken) Format(f fmt.State, verb rune) { _, _ = f.Write([]byte(t.String())) }

// Format makes every verb, %+v included, print String.
func (v Visit) Format(f fmt.State, verb rune) { _, _ = f.Write([]byte(v.String())) }

// LogValue keeps the hash out of logs.
func (t JoinToken) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", t.ID),
		slog.String("tenant_id", t.TenantID),
		slog.String("visit_id", t.VisitID),
		slog.String("role", string(t.Role)),
	)
}
