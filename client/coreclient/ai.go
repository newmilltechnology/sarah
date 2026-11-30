//go:build !assembly || m_ai

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The AI suggestion calls (/v1/ai/...). The server mounts them when it
// carries the ai module; when it does not, they answer 404, and with no
// local model configured the suggestion calls answer 503 "unavailable". A
// suggestion's text is record content: the window shows it as plain text
// and keeps it nowhere. Nothing here saves a suggestion anywhere: the
// person copies it into the owning module's form and saves that form.

// AIAction is an action the caller may ask for.
type AIAction struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Output string `json:"output"`
}

// AIActions is the answer to AIActions: whether the local model is
// configured, and the actions.
type AIActions struct {
	Available bool       `json:"available"`
	Actions   []AIAction `json:"actions"`
}

// AISuggestion is a suggestion as its requester sees it.
type AISuggestion struct {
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
func (s AISuggestion) String() string {
	return "coreclient.AISuggestion{ID:" + s.ID + " Status:" + s.Status + "}"
}

// GoString shows ids and the status only.
func (s AISuggestion) GoString() string { return s.String() }

// The decisions a person records on a suggestion.
const (
	AIUsed      = "used"
	AIEdited    = "edited"
	AIDiscarded = "discarded"
)

// AIActions lists the actions of module ("" for every module) the caller
// may ask for.
func (c *Client) AIActions(ctx context.Context, module string) (AIActions, error) {
	var out AIActions
	route := "/v1/ai/actions"
	if module != "" {
		route += "?" + url.Values{"module": {module}}.Encode()
	}
	return out, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// RequestAISuggestion asks for a suggestion of actionID on the record
// subjectID. It is queued; read it with AISuggestion.
func (c *Client) RequestAISuggestion(ctx context.Context, actionID, subjectID string) (AISuggestion, error) {
	var out struct {
		Suggestion AISuggestion `json:"suggestion"`
	}
	in := map[string]string{"action_id": actionID, "subject_id": subjectID}
	return out.Suggestion, c.call(ctx, http.MethodPost, "/v1/ai/suggestions", in, nil, &out)
}

// AISuggestion reads one of the caller's suggestions.
func (c *Client) AISuggestion(ctx context.Context, id string) (AISuggestion, error) {
	var out struct {
		Suggestion AISuggestion `json:"suggestion"`
	}
	return out.Suggestion, c.call(ctx, http.MethodGet, "/v1/ai/suggestions/"+url.PathEscape(id), nil, nil, &out)
}

// DecideAISuggestion records what the caller did with a suggestion:
// AIUsed, AIEdited or AIDiscarded.
func (c *Client) DecideAISuggestion(ctx context.Context, id, decision string) error {
	return c.call(ctx, http.MethodPost, "/v1/ai/suggestions/"+url.PathEscape(id)+"/decision",
		map[string]string{"decision": decision}, nil, nil)
}
