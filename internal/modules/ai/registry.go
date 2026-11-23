package ai

import (
	"errors"
	"regexp"
	"sort"
	"sync"
	"unicode/utf8"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Limits on what an action declares.
const (
	MaxInstructions  = 4000   // characters
	MaxOutputChars   = 8000   // a text output or one output field
	MaxChoices       = 50     // a choice output
	MaxChoiceChars   = 100    // one choice
	MaxOutFields     = 20     // a fields output
	MaxActionFields  = 40     // input fields an action declares
	MaxInputCeiling  = 100000 // MaxInputChars
	MaxActionClass   = phiguard.P1
	minChoices       = 2
	maxTitleChars    = 200
	maxActionIDChars = 72
)

var (
	// ErrBadAction is returned by Add for a definition the registry
	// refuses. Nothing is added.
	ErrBadAction = errors.New("ai: bad action definition")
	// ErrClosed is returned by Add once the wiring is done.
	ErrClosed = errors.New("ai: registry is closed")
)

var (
	idRE  = regexp.MustCompile(`^([a-z][a-z0-9]{1,30})\.[a-z][a-z0-9_]{0,40}$`)
	keyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// Registry holds every action of a build. Modules add to it in their Data
// hooks; the ai module closes it in its Jobs hook, after every Data hook
// has run. It is safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	actions map[string]Action
	closed  bool
}

// NewRegistry returns an empty, open Registry.
func NewRegistry() *Registry { return &Registry{actions: map[string]Action{}} }

// Close ends registration.
func (r *Registry) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

// Add registers one action. It refuses a malformed, duplicate or
// mismatched id; empty or unknown roles; a field phiguard has not
// registered, or one above MaxClass; MaxClass above P1; output settings
// that are missing or do not fit; and empty or over-long Instructions.
func (r *Registry) Add(a Action) error {
	if err := validate(a); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	if _, dup := r.actions[a.ID]; dup {
		return ErrBadAction
	}
	a.Roles = append([]authz.Role(nil), a.Roles...)
	a.Fields = append([]string(nil), a.Fields...)
	a.Choices = append([]string(nil), a.Choices...)
	a.OutFields = append([]Field(nil), a.OutFields...)
	r.actions[a.ID] = a
	return nil
}

func validate(a Action) error {
	if len(a.ID) > maxActionIDChars {
		return ErrBadAction
	}
	m := idRE.FindStringSubmatch(a.ID)
	if m == nil || m[1] != a.Module {
		return ErrBadAction
	}
	if a.Title == "" || utf8.RuneCountInString(a.Title) > maxTitleChars || a.Input == nil {
		return ErrBadAction
	}
	if len(a.Roles) == 0 {
		return ErrBadAction
	}
	for _, role := range a.Roles {
		if !authz.KnownRole(role) {
			return ErrBadAction
		}
	}
	if a.MaxClass < phiguard.P0 || a.MaxClass > MaxActionClass {
		return ErrBadAction
	}
	if len(a.Fields) == 0 || len(a.Fields) > MaxActionFields {
		return ErrBadAction
	}
	seen := map[string]bool{}
	for _, f := range a.Fields {
		class, ok := phiguard.ClassOf(f)
		if !ok || seen[f] || class < phiguard.P0 || class > a.MaxClass {
			return ErrBadAction
		}
		seen[f] = true
	}
	if a.Instructions == "" || !utf8.ValidString(a.Instructions) || utf8.RuneCountInString(a.Instructions) > MaxInstructions {
		return ErrBadAction
	}
	if a.MaxInputChars < 1 || a.MaxInputChars > MaxInputCeiling {
		return ErrBadAction
	}
	switch a.Output {
	case OutputText:
		if a.MaxChars < 1 || a.MaxChars > MaxOutputChars || len(a.Choices) != 0 || len(a.OutFields) != 0 {
			return ErrBadAction
		}
	case OutputChoice:
		if a.MaxChars != 0 || len(a.OutFields) != 0 || len(a.Choices) < minChoices || len(a.Choices) > MaxChoices {
			return ErrBadAction
		}
		seen := map[string]bool{}
		for _, c := range a.Choices {
			if c == "" || !utf8.ValidString(c) || utf8.RuneCountInString(c) > MaxChoiceChars || seen[c] {
				return ErrBadAction
			}
			seen[c] = true
		}
	case OutputFields:
		if a.MaxChars != 0 || len(a.Choices) != 0 || len(a.OutFields) == 0 || len(a.OutFields) > MaxOutFields {
			return ErrBadAction
		}
		seen := map[string]bool{}
		for _, f := range a.OutFields {
			if !keyRE.MatchString(f.Key) || seen[f.Key] || f.MaxChars < 1 || f.MaxChars > MaxOutputChars {
				return ErrBadAction
			}
			seen[f.Key] = true
		}
	default:
		return ErrBadAction
	}
	return nil
}

func (r *Registry) get(id string) (Action, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.actions[id]
	return a, ok
}

// all returns every action, sorted by id.
func (r *Registry) all() []Action {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Action, 0, len(r.actions))
	for _, a := range r.actions {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
