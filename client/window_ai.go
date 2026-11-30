//go:build !assembly || m_ai

package main

import (
	"bytes"
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
	"newmill-platform/internal/ids"
)

// The ai module's part of the window: one shared suggestion box that an
// owner module's page shows next to its own form, the box's script, and
// the discard route. There is no nav item and no page of its own: the
// owner modules add their actions and their "Suggest" buttons later.
//
// The box shows the label "AI suggestion: check before use", the text as
// plain escaped text (no HTML, no Markdown, no live links), a "Copy into
// form" button that fills the owner's field (ui/ai.js), and a "Discard"
// button. Nothing is saved by the box: the person saves the owner's form,
// and the owner's handler then calls recordAIDecision, which records used,
// or edited when the text was changed before the save.

//go:embed ui/ai.js
var aiJS []byte

// AIScriptTag is what an owner page that shows a box adds to its page.
const AIScriptTag = template.HTML(`<script src="/ai/box.js"></script>`)

func init() {
	registerWindow(windowModule{
		Name:  "ai",
		Match: prefixMatch("/ai"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.aiRoutes(w, r) },
	})
}

// aiAPI is the ai calls; *coreclient.Client has them.
type aiAPI interface {
	AIActions(ctx context.Context, module string) (coreclient.AIActions, error)
	RequestAISuggestion(ctx context.Context, actionID, subjectID string) (coreclient.AISuggestion, error)
	AISuggestion(ctx context.Context, id string) (coreclient.AISuggestion, error)
	DecideAISuggestion(ctx context.Context, id, decision string) error
}

var _ aiAPI = (*coreclient.Client)(nil)

func (h *liveHandler) aiAPI() (aiAPI, bool) {
	a, ok := h.api.(aiAPI)
	return a, ok
}

// aiWait bounds the window's own ai calls.
const aiWait = 5 * time.Second

// aiBoxValue is one copyable value: the owner's field id and the text.
type aiBoxValue struct {
	Label, Target, Text string
}

type aiBoxData struct {
	ID     string
	Values []aiBoxValue
	Back   string
}

var aiBoxTemplate = template.Must(template.New("aibox").Parse(`<section class="ai-box" data-ai-id="{{.ID}}">
<p class="ai-label"><strong>AI suggestion: check before use</strong></p>
{{range .Values}}{{if .Label}}<p class="ai-key">{{.Label}}</p>{{end}}<pre class="ai-text" data-ai-value data-ai-target="{{.Target}}">{{.Text}}</pre>
{{end}}<button type="button" data-ai-copy>Copy into form</button>
<form method="post" action="/ai/discard" class="ai-discard"><input type="hidden" name="id" value="{{.ID}}"><input type="hidden" name="back" value="{{.Back}}"><button type="submit">Discard</button></form>
</section>`))

// aiSuggestionBox renders a ready suggestion for the owner's field target
// (its element id). A fields suggestion fills target + "-" + key for each
// key. back is the owner page's own path, to return to after a discard.
// Anything not ready renders nothing. Place the box outside the owner's
// form: it carries its own discard form.
func aiSuggestionBox(s coreclient.AISuggestion, target, back string) template.HTML {
	if s.Status != "ready" || !ids.IsUUID(s.ID) {
		return ""
	}
	d := aiBoxData{ID: s.ID, Back: safeBack(back)}
	switch {
	case len(s.Fields) > 0:
		keys := make([]string, 0, len(s.Fields))
		for k := range s.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			d.Values = append(d.Values, aiBoxValue{Label: k, Target: target + "-" + k, Text: s.Fields[k]})
		}
	case s.Choice != "":
		d.Values = []aiBoxValue{{Target: target, Text: s.Choice}}
	default:
		d.Values = []aiBoxValue{{Target: target, Text: s.Text}}
	}
	var b bytes.Buffer
	if err := aiBoxTemplate.Execute(&b, d); err != nil {
		return ""
	}
	return template.HTML(b.String())
}

// safeBack keeps a return path inside the window: one leading slash, no
// scheme, no host.
func safeBack(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n") || len(p) > 300 {
		return "/"
	}
	return p
}

// aiDecisionFromForm reads the marks ui/ai.js put on the owner's form: the
// suggestion's id and "used" or "edited". ok is false when there are none.
func aiDecisionFromForm(r *http.Request) (id, decision string, ok bool) {
	id, decision = r.PostFormValue("ai_suggestion"), r.PostFormValue("ai_decision")
	if !ids.IsUUID(id) || (decision != coreclient.AIUsed && decision != coreclient.AIEdited) {
		return "", "", false
	}
	return id, decision, true
}

// recordAIDecision is called by an owner's handler after its own form was
// saved: it records used or edited for the suggestion the form carried.
// It never changes what was saved; an error is dropped (the save stands).
func (h *liveHandler) recordAIDecision(r *http.Request) {
	id, decision, ok := aiDecisionFromForm(r)
	if !ok {
		return
	}
	a, ok := h.aiAPI()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), aiWait)
	defer cancel()
	_ = a.DecideAISuggestion(ctx, id, decision)
}

// aiRoutes serves the box's script and the discard.
func (h *liveHandler) aiRoutes(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/ai/box.js" && r.Method == http.MethodGet:
		serveBytes(w, r, "text/javascript; charset=utf-8", aiJS)
	case r.URL.Path == "/ai/discard" && r.Method == http.MethodPost:
		id, back := r.PostFormValue("id"), safeBack(r.PostFormValue("back"))
		if a, ok := h.aiAPI(); ok && ids.IsUUID(id) {
			ctx, cancel := context.WithTimeout(r.Context(), aiWait)
			if err := a.DecideAISuggestion(ctx, id, coreclient.AIDiscarded); h.signedOutOn(err) {
				cancel()
				redirect(w, "/signin")
				return
			}
			cancel()
		}
		redirect(w, back)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}
