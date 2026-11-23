// Package settings is the core's per-clinic settings mechanism that modules
// plug into (Nicky, 2026-11-20: the core keeps every setting; a clinic build
// locks what it must).
//
// A module declares its settings as Defs, keyed "<module>.<name>", and hands
// them to a Registry. Values live per clinic in a Store as text, checked
// against the Def before saving; Get returns the Def's default when a clinic
// has set nothing. A ship-time lock (Locks, from NEWMILL_LOCKED_SETTINGS)
// freezes exact keys, a module ("notes.*") or everything ("all").
//
// A setting holds configuration, never client data.
package settings

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "time/tzdata" // zone names check the same on every machine
)

// Kind is how a setting's value is read.
type Kind string

const (
	Bool   Kind = "bool"   // "true" or "false"
	Choice Kind = "choice" // one of Choices
	Int    Kind = "int"    // a whole number within Min and Max
	Text   Kind = "text"   // up to MaxText characters
	Zone   Kind = "zone"   // an IANA time zone name, or "" for the server's own
)

// MaxText is the longest Text value.
const MaxText = 500

// Def declares one setting.
type Def struct {
	Key     string // "<module>.<name>", lower-case letters, digits and _
	Label   string
	Help    string
	Kind    Kind
	Default string
	Choices []string // Choice only
	Min     int      // Int only
	Max     int      // Int only
}

// Module is the part of the key before the dot.
func (d Def) Module() string { return strings.SplitN(d.Key, ".", 2)[0] }

var keyRE = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

var (
	// ErrUnknown is returned for a key no module declared.
	ErrUnknown = errors.New("settings: unknown setting")
	// ErrInvalid is returned for a value its Def does not allow.
	ErrInvalid = errors.New("settings: value not allowed")
	// ErrLocked is returned when the key is locked for this build.
	ErrLocked = errors.New("settings: setting is locked")
	// ErrBadDef is returned by Register for a malformed or repeated Def.
	ErrBadDef = errors.New("settings: bad definition")
)

// Check reports whether value is allowed for d, and returns it cleaned.
func (d Def) Check(value string) (string, error) {
	v := strings.TrimSpace(value)
	switch d.Kind {
	case Bool:
		if v != "true" && v != "false" {
			return "", ErrInvalid
		}
	case Choice:
		for _, c := range d.Choices {
			if c == v {
				return v, nil
			}
		}
		return "", ErrInvalid
	case Int:
		n, err := strconv.Atoi(v)
		if err != nil || n < d.Min || n > d.Max {
			return "", ErrInvalid
		}
		v = strconv.Itoa(n)
	case Zone:
		if v != "" {
			if _, err := time.LoadLocation(v); err != nil || v == "Local" {
				return "", ErrInvalid
			}
		}
	case Text:
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxText {
			return "", ErrInvalid
		}
	default:
		return "", ErrInvalid
	}
	return v, nil
}

// Registry holds every declared setting. It is safe for concurrent use.
type Registry struct {
	mu   sync.RWMutex
	defs map[string]Def
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{defs: map[string]Def{}} }

// Register adds a module's Defs; a malformed, repeated or default-invalid
// Def is ErrBadDef and nothing is added.
func (r *Registry) Register(defs ...Def) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, d := range defs {
		if !keyRE.MatchString(d.Key) || d.Label == "" || seen[d.Key] {
			return ErrBadDef
		}
		if _, dup := r.defs[d.Key]; dup {
			return ErrBadDef
		}
		if _, err := d.Check(d.Default); err != nil {
			return ErrBadDef
		}
		seen[d.Key] = true
	}
	for _, d := range defs {
		r.defs[d.Key] = d
	}
	return nil
}

// Def returns the Def of key.
func (r *Registry) Def(key string) (Def, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.defs[key]
	return d, ok
}

// All returns every Def, by module then key.
func (r *Registry) All() []Def {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Def, 0, len(r.defs))
	for _, d := range r.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Locks is a build's ship-time lock list: exact keys, "<module>.*" or "all".
type Locks []string

// Locked reports whether key is locked.
func (l Locks) Locked(key string) bool {
	module := strings.SplitN(key, ".", 2)[0]
	for _, x := range l {
		if x == "all" || x == key || x == module+".*" {
			return true
		}
	}
	return false
}

// ParseLocks splits a comma-separated lock list.
func ParseLocks(v string) Locks {
	var out Locks
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Store keeps values per clinic. Implementations must be safe for
// concurrent use.
type Store interface {
	// Values returns the clinic's saved values by key.
	Values(ctx context.Context, tenantID string) (map[string]string, error)
	// Put saves one value.
	Put(ctx context.Context, tenantID, key, value, by string, at time.Time) error
}

// Settings reads and changes settings for clinics.
type Settings struct {
	Registry *Registry
	Store    Store
	Locks    Locks
}

// Get returns the clinic's value of key, or its default when unset.
func (s *Settings) Get(ctx context.Context, tenantID, key string) (string, error) {
	d, ok := s.Registry.Def(key)
	if !ok {
		return "", ErrUnknown
	}
	vals, err := s.Store.Values(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if v, ok := vals[key]; ok {
		if clean, err := d.Check(v); err == nil {
			return clean, nil
		}
	}
	return d.Default, nil
}

// Bool is Get read as a boolean.
func (s *Settings) Bool(ctx context.Context, tenantID, key string) (bool, error) {
	v, err := s.Get(ctx, tenantID, key)
	return v == "true", err
}

// Row is one setting as the Settings page shows it.
type Row struct {
	Def
	Value  string
	Locked bool
}

// Rows returns every setting with the clinic's value and its lock.
func (s *Settings) Rows(ctx context.Context, tenantID string) ([]Row, error) {
	vals, err := s.Store.Values(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []Row
	for _, d := range s.Registry.All() {
		v := d.Default
		if saved, ok := vals[d.Key]; ok {
			if clean, err := d.Check(saved); err == nil {
				v = clean
			}
		}
		out = append(out, Row{Def: d, Value: v, Locked: s.Locks.Locked(d.Key)})
	}
	return out, nil
}

// Set checks and saves a value. The caller decides who may (an admin after
// MFA) and audits it.
func (s *Settings) Set(ctx context.Context, tenantID, key, value, by string, at time.Time) error {
	d, ok := s.Registry.Def(key)
	if !ok {
		return ErrUnknown
	}
	if s.Locks.Locked(key) {
		return ErrLocked
	}
	clean, err := d.Check(value)
	if err != nil {
		return err
	}
	return s.Store.Put(ctx, tenantID, key, clean, by, at)
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu   sync.Mutex
	vals map[string]map[string]string
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{vals: map[string]map[string]string{}} }

// Values implements Store.
func (m *MemoryStore) Values(ctx context.Context, tenantID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.vals[tenantID] {
		out[k] = v
	}
	return out, nil
}

// Put implements Store.
func (m *MemoryStore) Put(ctx context.Context, tenantID, key, value, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vals[tenantID] == nil {
		m.vals[tenantID] = map[string]string{}
	}
	m.vals[tenantID][key] = value
	return nil
}

// CoreTimeZone is the core's own setting: the business's time zone, which
// every module reads (Nicky's plan v2, 2026-11-22: one setting, not one per
// module). Empty means the server's own zone.
const CoreTimeZone = "core.time_zone"

// CoreDefs are the core's own settings, registered in every build.
func CoreDefs() []Def {
	return []Def{{Key: CoreTimeZone, Label: "Time zone", Kind: Zone, Default: "",
		Help: "The time zone of the business, such as America/Chicago. Empty uses this computer's."}}
}

// Location is the business's time zone: the core setting, or the server's
// zone when it is empty.
func (s *Settings) Location(ctx context.Context, tenantID string) (*time.Location, error) {
	v, err := s.Get(ctx, tenantID, CoreTimeZone)
	if err != nil {
		return nil, err
	}
	if v == "" {
		return time.Local, nil
	}
	return time.LoadLocation(v)
}
