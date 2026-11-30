//go:build !assembly || m_tasks

package main

import (
	"context"
	"net/http"
	"time"
)

// The tasks and work orders module's part of the window: the work list for
// each kind of record work attaches to, an item with its comments and the
// administrator's decisions, the approved vendors, and the signed-in
// staff member's own work (live_tasks.go). It is a neutral module, so it
// shows in every build; the records work attaches to come from the
// modules that register them.
func init() {
	registerWindow(windowModule{
		Name:  "tasks",
		Nav:   []navLink{{Key: "work", Label: "Work", Href: "/work", Count: myOpenWork}},
		Match: prefixMatch("/work"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.tasksRoutes(w, r) },
	})
}

// myOpenWork is the number of items assigned to the caller that are not
// finished, for the nav link. It asks the server with a short deadline;
// any error shows no number.
func myOpenWork(h *liveHandler, r *http.Request) int {
	t, ok := h.tasksAPI()
	if !ok {
		return 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	items, err := t.MyTasks(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, it := range items {
		if !taskFinal(it.Status) {
			n++
		}
	}
	return n
}
