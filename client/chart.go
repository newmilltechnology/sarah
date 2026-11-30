package main

import (
	"net/http"
	"strings"

	"newmill-platform/client/coreclient"
)

// Chart parts: what a module adds to a customer's page and to the customer
// list, from its own build-tagged file (the clinical layer's notes and
// care team, window_clinical.go). The customer page itself is the
// customers module's; it knows no part by name. A build without the
// module has none of its part.

// chartIn is what a part's Load is given for one customer.
type chartIn struct {
	ID    string
	Me    coreclient.Me
	Staff []coreclient.Staff
}

// chartPart is one module's part of the customer pages.
type chartPart struct {
	Name string
	// Load gives the part's data for the customer page, under
	// chartView.Parts[Name]. The page's templates for the part are the
	// part's own (livePages additions in its file).
	Load func(h *liveHandler, r *http.Request, in chartIn) any
	// Actions are the part's posts, under /clients/<id>/<action>. Each
	// returns the notice to show, or formErr for a form to fix (the page is
	// shown again with it), or err from the server.
	Actions map[string]func(h *liveHandler, r *http.Request, id string) (notice, formErr string, err error)
	// BodyLimit, when set, is the largest body the part takes on an action.
	BodyLimit map[string]int64
	// ListNotice, when set, is a line the customer list shows ("" none).
	ListNotice func(h *liveHandler, r *http.Request) string
}

var chartParts []chartPart

// registerChartPart adds a module's part; each part file calls it from
// init.
func registerChartPart(p chartPart) {
	if p.Name == "" || p.Load == nil {
		panic("window: bad chart part " + p.Name)
	}
	for _, x := range chartParts {
		if x.Name == p.Name {
			panic("window: chart part registered twice: " + p.Name)
		}
	}
	chartParts = append(chartParts, p)
}

// chartPartsData is every part's data for one customer.
func chartPartsData(h *liveHandler, r *http.Request, in chartIn) map[string]any {
	out := map[string]any{}
	for _, p := range chartParts {
		out[p.Name] = p.Load(h, r, in)
	}
	return out
}

// chartAction is the part action named action, or nil.
func chartAction(action string) func(h *liveHandler, r *http.Request, id string) (string, string, error) {
	for _, p := range chartParts {
		if a, ok := p.Actions[action]; ok {
			return a
		}
	}
	return nil
}

// chartNotices is the parts' lines for the customer list.
func chartNotices(h *liveHandler, r *http.Request) []string {
	var out []string
	for _, p := range chartParts {
		if p.ListNotice != nil {
			if n := p.ListNotice(h, r); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// chartBodyLimit is the largest body a part takes on path, a customer
// page's action (/clients/<id>/<action>); zero when none says.
func chartBodyLimit(path string) int64 {
	rest, ok := strings.CutPrefix(path, "/clients/")
	if !ok {
		return 0
	}
	_, action, ok := strings.Cut(rest, "/")
	if !ok {
		return 0
	}
	var max int64
	for _, p := range chartParts {
		if l := p.BodyLimit[action]; l > max {
			max = l
		}
	}
	return max
}
