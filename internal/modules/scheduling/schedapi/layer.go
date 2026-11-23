package schedapi

import (
	"errors"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
)

// Words are the names scheduling shows for its things. The base module's
// are neutral; one layer per build may replace them.
type Words struct {
	Staff          string // one staff member: "Staff member"
	StaffPlural    string
	Customer       string
	CustomerPlural string
	BookableType   string
	Appointment    string
}

// NeutralWords are the base module's words.
func NeutralWords() Words {
	return Words{
		Staff:          "Staff member",
		StaffPlural:    "Staff",
		Customer:       "Customer",
		CustomerPlural: "Customers",
		BookableType:   "Booking type",
		Appointment:    "Appointment",
	}
}

func (w Words) complete() bool {
	return w.Staff != "" && w.StaffPlural != "" && w.Customer != "" && w.CustomerPlural != "" &&
		w.BookableType != "" && w.Appointment != ""
}

// Link is one link a layer shows on an appointment, such as the clinical
// layer's progress note. Href is a path in the staff window.
type Link struct {
	Kind  string
	Label string
	Href  string
}

// LinkFunc gives a layer's link for appt; ok is false when it has none.
type LinkFunc func(appt scheduling.Appointment) (link Link, ok bool)

// AccessRule lets a layer allow an actor one more action on an
// appointment the base rules refuse, such as a staff member on the
// customer's care team viewing it. Only access.View is asked today. A rule
// can only add; the core decision and tenant checks still apply.
type AccessRule func(actor authz.Actor, action access.Action, appt scheduling.Appointment) bool

var (
	// ErrFrozen is a change to the Layer after scheduling froze it.
	ErrFrozen = errors.New("schedapi: layer is frozen")
	// ErrLayer is a malformed or repeated registration.
	ErrLayer = errors.New("schedapi: bad layer registration")
)

type namedLink struct {
	kind string
	fn   LinkFunc
}

// Layer is where an industry layer clips into scheduling. Registrations
// happen in Data hooks; scheduling freezes it in its Jobs hook, after
// which it only reads. Safe for concurrent use.
type Layer struct {
	mu       sync.RWMutex
	frozen   bool
	wordsSet bool
	words    Words
	links    []namedLink
	rules    []AccessRule
}

// NewLayer returns a Layer with the neutral words and no links or rules.
func NewLayer() *Layer {
	return &Layer{words: NeutralWords()}
}

// SetWords replaces the neutral words, once per build, with every word
// given.
func (l *Layer) SetWords(w Words) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.frozen:
		return ErrFrozen
	case l.wordsSet || !w.complete():
		return ErrLayer
	}
	l.words, l.wordsSet = w, true
	return nil
}

// Words returns the build's words.
func (l *Layer) Words() Words {
	if l == nil {
		return NeutralWords()
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.words
}

// RegisterLink adds a link kind; a kind is registered once.
func (l *Layer) RegisterLink(kind string, fn LinkFunc) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozen {
		return ErrFrozen
	}
	if kind == "" || fn == nil {
		return ErrLayer
	}
	for _, n := range l.links {
		if n.kind == kind {
			return ErrLayer
		}
	}
	l.links = append(l.links, namedLink{kind: kind, fn: fn})
	return nil
}

// Links returns every registered link appt has, in registration order.
func (l *Layer) Links(appt scheduling.Appointment) []Link {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []Link
	for _, n := range l.links {
		if link, ok := n.fn(appt); ok {
			link.Kind = n.kind
			out = append(out, link)
		}
	}
	return out
}

// RegisterAccessRule adds an access rule.
func (l *Layer) RegisterAccessRule(rule AccessRule) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozen {
		return ErrFrozen
	}
	if rule == nil {
		return ErrLayer
	}
	l.rules = append(l.rules, rule)
	return nil
}

// Allows reports whether any registered rule allows actor action on appt.
// A disabled actor, or one from another tenant, is never allowed.
func (l *Layer) Allows(actor authz.Actor, action access.Action, appt scheduling.Appointment) bool {
	if l == nil || actor.Disabled || actor.TenantID == "" || actor.TenantID != appt.TenantID {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, r := range l.rules {
		if r(actor, action, appt) {
			return true
		}
	}
	return false
}

// Freeze ends registration. Calling it again does nothing.
func (l *Layer) Freeze() {
	l.mu.Lock()
	l.frozen = true
	l.mu.Unlock()
}
