package notify

import (
	"regexp"
	"sync"
	"unicode/utf8"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Var is one placeholder a registered template uses.
type Var struct {
	// Name is the placeholder, written {{name}} in a text.
	Name string
	// Class is the value's class: P0 or P1. Nothing above P1 is ever a
	// placeholder.
	Class phiguard.Class
	// LowerOnly marks a value only Lower texts may carry, such as a staff
	// member's name. It never appears in a Full text.
	LowerOnly bool
}

// Text is one channel's wording of a template at one content level.
type Text struct {
	Channel Channel
	Level   switches.Level
	// Subject is required for email and empty for SMS.
	Subject string
	Body    string
}

// Template is a module's message: its id, placeholders and wording. Every
// channel it supports has a Full text, which follows the minimum-content
// rule; a Lower text is optional.
type Template struct {
	// ID is "<module>.<name>", lower case, e.g. "scheduling.reminder".
	ID    TemplateID
	Vars  []Var
	Texts []Text
}

// Templates fills registered templates; *Registry is one.
type Templates interface {
	Fill(id TemplateID, c Channel, level switches.Level, vars map[string]string) (Rendered, error)
}

// ErrBadTemplate is returned by Register for a template that breaks a rule,
// a repeated id, or any registration after Freeze. Its text is the code only.
var ErrBadTemplate error = &phiguard.ClientError{Code: phiguard.ErrInvalid}

var (
	templateIDRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}\.[a-z][a-z0-9_]{0,40}$`)
	varNameRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

type regKey struct {
	channel Channel
	level   switches.Level
}

type registered struct {
	vars  map[string]Var
	texts map[regKey]text
}

// Registry holds the templates the build's modules register while the
// server is wired. After Freeze nothing more can be added, so no wording is
// ever made at run time. It is safe for concurrent use.
type Registry struct {
	mu     sync.RWMutex
	frozen bool
	items  map[TemplateID]registered
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{items: map[TemplateID]registered{}} }

// Register checks and adds ts, all or nothing.
func (r *Registry) Register(ts ...Template) error {
	checked := make(map[TemplateID]registered, len(ts))
	for _, t := range ts {
		reg, ok := checkTemplate(t)
		if !ok {
			return ErrBadTemplate
		}
		if _, dup := checked[t.ID]; dup {
			return ErrBadTemplate
		}
		checked[t.ID] = reg
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return ErrBadTemplate
	}
	for id := range checked {
		if _, dup := r.items[id]; dup {
			return ErrBadTemplate
		}
	}
	for id, reg := range checked {
		r.items[id] = reg
	}
	return nil
}

// Freeze ends registration.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// Has reports whether id is registered with a text for channel c.
func (r *Registry) Has(id TemplateID, c Channel) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.items[id].texts[regKey{c, switches.Full}]
	return ok
}

// Fill renders template id for channel c at level, from vars.
//
// At Lower, the Lower text is used when there is one and every LowerOnly
// value it needs is given; otherwise the Full text is. LowerOnly values given
// for a Full text are dropped. Any other key the chosen text does not use is
// refused. Every placeholder needs a value of at most 64 characters with no
// control character, "{{" or "}}"; substitution is one pass; an SMS body is
// at most 320 characters.
func (r *Registry) Fill(id TemplateID, c Channel, level switches.Level, vars map[string]string) (Rendered, error) {
	r.mu.RLock()
	reg, ok := r.items[id]
	r.mu.RUnlock()
	if !ok {
		return Rendered{}, ErrUnknownTemplate
	}
	full, ok := reg.texts[regKey{c, switches.Full}]
	if !ok || (level != switches.Full && level != switches.Lower) {
		return Rendered{}, ErrUnknownTemplate
	}
	t := full
	if level == switches.Lower {
		if lower, ok := reg.texts[regKey{c, switches.Lower}]; ok && hasValues(lower, reg.vars, vars) {
			t = lower
		}
	}
	used := placeholders(t.subject + t.body)
	clean := make(map[string]string, len(vars))
	for k, v := range vars {
		if !used[k] {
			if dv, ok := reg.vars[k]; ok && dv.LowerOnly {
				continue
			}
			return Rendered{}, ErrVarNotAllowed
		}
		clean[k] = v
	}
	for k := range used {
		v, ok := clean[k]
		if !ok || v == "" {
			return Rendered{}, ErrMissingVar
		}
		if !goodValue(v) {
			return Rendered{}, ErrBadValue
		}
	}
	out := Rendered{TemplateID: id, Channel: c, Subject: substitute(t.subject, clean), Body: substitute(t.body, clean)}
	if c == ChannelSMS && utf8.RuneCountInString(out.Body) > maxSMS {
		return Rendered{}, ErrTooLong
	}
	return out, nil
}

// hasValues reports whether vars gives every LowerOnly value t uses.
func hasValues(t text, decl map[string]Var, vars map[string]string) bool {
	for k := range placeholders(t.subject + t.body) {
		if decl[k].LowerOnly && vars[k] == "" {
			return false
		}
	}
	return true
}

// checkTemplate applies every registration rule to t.
func checkTemplate(t Template) (registered, bool) {
	if !templateIDRE.MatchString(string(t.ID)) || len(t.Texts) == 0 {
		return registered{}, false
	}
	reg := registered{vars: map[string]Var{}, texts: map[regKey]text{}}
	for _, v := range t.Vars {
		if !varNameRE.MatchString(v.Name) || (v.Class != phiguard.P0 && v.Class != phiguard.P1) {
			return registered{}, false
		}
		if _, dup := reg.vars[v.Name]; dup {
			return registered{}, false
		}
		reg.vars[v.Name] = v
	}
	seen := map[string]bool{}
	for _, x := range t.Texts {
		k := regKey{x.Channel, x.Level}
		if !x.Channel.Valid() || (x.Level != switches.Full && x.Level != switches.Lower) {
			return registered{}, false
		}
		if _, dup := reg.texts[k]; dup || x.Body == "" || !utf8.ValidString(x.Subject+x.Body) {
			return registered{}, false
		}
		switch x.Channel {
		case ChannelEmail:
			if x.Subject == "" || !oneLine(x.Subject) {
				return registered{}, false
			}
		case ChannelSMS:
			if x.Subject != "" || utf8.RuneCountInString(x.Body) > maxSMS {
				return registered{}, false
			}
		}
		if !balanced(x.Subject) || !balanced(x.Body) {
			return registered{}, false
		}
		for name := range placeholders(x.Subject + x.Body) {
			v, ok := reg.vars[name]
			if !ok || (v.LowerOnly && x.Level == switches.Full) {
				return registered{}, false
			}
			seen[name] = true
		}
		reg.texts[k] = text{subject: x.Subject, body: x.Body}
	}
	for k := range reg.texts {
		if _, ok := reg.texts[regKey{k.channel, switches.Full}]; !ok {
			return registered{}, false
		}
	}
	for name := range reg.vars {
		if !seen[name] {
			return registered{}, false
		}
	}
	return reg, true
}

// oneLine reports whether s has no line break or other control character.
func oneLine(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// balanced reports whether every "{{" in s is closed by "}}" before the next
// "{{", and no "}}" stands alone, so placeholders cannot be misread.
func balanced(s string) bool {
	open := false
	for i := 0; i+1 < len(s); i++ {
		switch s[i : i+2] {
		case "{{":
			if open {
				return false
			}
			open = true
			i++
		case "}}":
			if !open {
				return false
			}
			open = false
			i++
		}
	}
	return !open
}
