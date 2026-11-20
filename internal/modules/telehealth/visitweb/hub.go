package visitweb

import (
	"encoding/json"
	"errors"
	"sync"

	"newmill-platform/internal/modules/telehealth"
)

// MaxSignalBytes bounds one signaling message's data (an SDP offer or
// answer, or one ICE candidate).
const MaxSignalBytes = 16 << 10

// hubBuffer is how many messages wait for a slow reader before more are
// dropped.
const hubBuffer = 64

// The message types the hub carries. Ready is sent by the client once it
// is admitted and set up, and asks the clinician for a fresh offer. Peer is
// sent by the hub itself when the other side connects.
const (
	TypeOffer  = "offer"
	TypeAnswer = "answer"
	TypeICE    = "ice"
	TypeBye    = "bye"
	TypeReady  = "ready"
	TypePeer   = "peer"
)

var (
	// ErrNoPeer means the other side is not connected.
	ErrNoPeer = errors.New("visitweb: the other side is not connected")
	// ErrSlow means the other side's queue is full and the message was
	// dropped.
	ErrSlow = errors.New("visitweb: the other side is not reading")
)

// Message is one signaling message between the two sides of a visit. Data
// is opaque to the server: it is passed on, never read, logged or stored.
type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

type seat struct {
	ch chan Message
}

type hubKey struct {
	tenantID, visitID string
	role              telehealth.Role
}

// Hub passes signaling messages between the clinician and the client of a
// visit, in memory. Each side holds at most one connection; a new one
// replaces the old. Nothing is stored. It is safe for concurrent use.
type Hub struct {
	mu    sync.Mutex
	seats map[hubKey]*seat
}

// NewHub returns an empty Hub.
func NewHub() *Hub { return &Hub{seats: map[hubKey]*seat{}} }

func other(r telehealth.Role) telehealth.Role {
	if r == telehealth.ClinicianRole {
		return telehealth.ClientRole
	}
	return telehealth.ClinicianRole
}

// Subscribe connects one side of a visit and returns its message channel and
// a function to disconnect. A side already connected is replaced: its
// channel is closed. The other side, if connected, is sent a Peer message.
func (h *Hub) Subscribe(tenantID, visitID string, role telehealth.Role) (<-chan Message, func()) {
	k := hubKey{tenantID, visitID, role}
	s := &seat{ch: make(chan Message, hubBuffer)}
	h.mu.Lock()
	if old, ok := h.seats[k]; ok {
		close(old.ch)
	}
	h.seats[k] = s
	if peer, ok := h.seats[hubKey{tenantID, visitID, other(role)}]; ok {
		select {
		case peer.ch <- Message{Type: TypePeer}:
		default:
		}
	}
	h.mu.Unlock()
	return s.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if cur, ok := h.seats[k]; ok && cur == s {
			delete(h.seats, k)
			close(s.ch)
		}
	}
}

// Send passes m from one side of a visit to the other.
func (h *Hub) Send(tenantID, visitID string, from telehealth.Role, m Message) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	peer, ok := h.seats[hubKey{tenantID, visitID, other(from)}]
	if !ok {
		return ErrNoPeer
	}
	select {
	case peer.ch <- m:
		return nil
	default:
		return ErrSlow
	}
}
