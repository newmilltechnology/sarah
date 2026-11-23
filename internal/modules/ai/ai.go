// Package ai is the AI gateway, a neutral base module (API v1, approved by
// core 2026-11-23): a module registers an Action, staff ask for a
// suggestion on one record, a local model writes it, and the person copies
// it into the owning module's own form and saves it there.
//
// Three rules hold the design up, and each is enforced in code, never by a
// setting:
//
//  1. AI only suggests. There is no apply, accept or write callback, and this
//     package never calls another module's write path. It records only what
//     the person decided: used, edited or discarded.
//  2. Local only. The backend's endpoint must be a loopback address
//     (llamacpp refuses any other), and the module's Data hook stops
//     start-up when it is not.
//  3. Owners read as the actor. An Action's Input calls the owning module's
//     own service as the signed-in person, so that module's policy and audit
//     run. This package gets no database pool beyond its own store and
//     imports no other module; a test keeps it that way.
//
// Content (what Input returns and what the model writes) is never logged,
// audited or put in an error. At rest the model's output is sealed with the
// field key, bound to its tenant and suggestion; Input's parts live in
// memory only, between the request and the worker.
package ai

import (
	"context"
	"log/slog"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// ServiceName is the name the module publishes its *Registry under.
const ServiceName = "ai"

// JobName is the purge job's name, and the SystemJob the worker and the
// purge act as.
const JobName = "ai.purge"

// System is the system job the worker and purge audit as.
var System = authz.SystemJob{Name: "ai"}

// Output kinds.
const (
	OutputText   = "text"   // free text, up to Action.MaxChars
	OutputChoice = "choice" // one of Action.Choices
	OutputFields = "fields" // one text per Action.OutFields entry
)

// Suggestion statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusReady     = "ready"
	StatusUsed      = "used"
	StatusEdited    = "edited"
	StatusDiscarded = "discarded"
	StatusExpired   = "expired"
	StatusRefused   = "refused"
	StatusFailed    = "failed"
)

// Decisions a person records on a ready suggestion.
const (
	DecisionUsed      = StatusUsed
	DecisionEdited    = StatusEdited
	DecisionDiscarded = StatusDiscarded
)

// Codes: why a request was refused or a suggestion failed. They reach the
// client as the error code and nothing more.
const (
	CodeBusy          phiguard.Code = "busy"
	CodeLimit         phiguard.Code = "limit"
	CodeTooLarge      phiguard.Code = "too_large"
	CodeClass         phiguard.Code = "class"
	CodeUnavailable   phiguard.Code = "unavailable"
	CodeTimeout       phiguard.Code = "timeout"
	CodeInvalidOutput phiguard.Code = "invalid_output"
)

// Field is one output field of a "fields" action.
type Field struct {
	Key      string
	MaxChars int
}

// Part is one piece of a record that Input hands the model. Field is its
// phiguard name; Label is the words shown to the model ahead of it.
type Part struct {
	Field string
	Label string
	Text  string
}

// String shows the field only.
func (p Part) String() string { return "ai.Part{Field:" + p.Field + "}" }

// GoString shows the field only.
func (p Part) GoString() string { return p.String() }

// LogValue logs the field only.
func (p Part) LogValue() slog.Value { return slog.GroupValue(slog.String("field", p.Field)) }

// InputFunc reads one record through the owning module's own service, as
// the actor, and returns the parts the action declared.
type InputFunc func(ctx context.Context, a authz.Actor, subjectID string) ([]Part, error)

// Action is one kind of suggestion a module offers.
type Action struct {
	// ID is "<module>.<name>"; its module part must equal Module.
	ID     string
	Module string
	Title  string
	// Roles may ask for it; at least one, each a known role.
	Roles []authz.Role
	// Fields are the phiguard names Input may return, each registered and
	// at most MaxClass.
	Fields []string
	// MaxClass is the highest class the action reads: P0 or P1 in v1.
	MaxClass phiguard.Class
	// Instructions are the action's words to the model, fixed at Add.
	Instructions string
	// Output is OutputText, OutputChoice or OutputFields.
	Output string
	// MaxChars caps a text output.
	MaxChars int
	// Choices are a choice output's answers.
	Choices []string
	// OutFields are a fields output's keys and caps.
	OutFields []Field
	// MaxInputChars caps what Input may return, in characters, all parts
	// together; the clinic's ai.max_input_chars may lower it.
	MaxInputChars int
	Input         InputFunc
}

// Suggestion is a request and, once ready, what the model suggested.
type Suggestion struct {
	ID        string            `json:"id"`
	ActionID  string            `json:"action_id"`
	SubjectID string            `json:"subject_id"`
	Status    string            `json:"status"`
	Text      string            `json:"text,omitempty"`
	Choice    string            `json:"choice,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	Code      string            `json:"code,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
}

// String shows ids and the status only.
func (s Suggestion) String() string {
	return "ai.Suggestion{ID:" + s.ID + " ActionID:" + s.ActionID + " Status:" + s.Status + "}"
}

// GoString shows ids and the status only.
func (s Suggestion) GoString() string { return s.String() }

// LogValue logs ids and the status only.
func (s Suggestion) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", s.ID), slog.String("action_id", s.ActionID), slog.String("status", s.Status))
}

// ActionInfo is an action as the window lists it.
type ActionInfo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Output string `json:"output"`
}

// Prompt is what the gateway sends a backend: a system message (the fixed
// preamble and the action's instructions, never stored content), a user
// message (the fenced parts), and the output's shape. No tools, no history.
type Prompt struct {
	System    string
	User      string
	Output    string
	Choices   []string
	OutFields []Field
	MaxTokens int
}

// String shows the shape only.
func (p Prompt) String() string { return "ai.Prompt{Output:" + p.Output + "}" }

// GoString shows the shape only.
func (p Prompt) GoString() string { return p.String() }

// LogValue logs the shape only.
func (p Prompt) LogValue() slog.Value { return slog.GroupValue(slog.String("output", p.Output)) }

// Output is a backend's raw answer: the model's message content.
type Output struct {
	Content string
}

// String shows nothing of the content.
func (o Output) String() string { return "ai.Output{}" }

// GoString shows nothing of the content.
func (o Output) GoString() string { return o.String() }

// LogValue logs nothing of the content.
func (o Output) LogValue() slog.Value { return slog.IntValue(len(o.Content)) }

// Usage is a completion's token counts.
type Usage struct {
	TokensIn, TokensOut int
}

// Backend is a local model server.
type Backend interface {
	// Name is the backend's kind, such as "llamacpp".
	Name() string
	// Ceiling is the highest class of data it may be sent.
	Ceiling() phiguard.Class
	// Model is the model's id and sha256, as the backend reported it and
	// the configuration pinned it.
	Model() (id, sha256 string)
	// Complete runs one prompt. An error is a code (CodeTimeout,
	// CodeUnavailable), never content.
	Complete(ctx context.Context, p Prompt) (Output, Usage, error)
	// Health reports whether the backend answers.
	Health(ctx context.Context) error
}

func clientErr(c phiguard.Code) error { return &phiguard.ClientError{Code: c} }
