//go:build !assembly || m_messaging

package main

import (
	"context"
	"net/http"
	"time"
)

// The secure messaging module's part of the window: the staff inbox, a
// conversation and its reply form (live_messaging.go). It shows in the
// builds that carry customers the staff may write to; the property build
// joins when its residents use the neutral customers module.
func init() {
	registerWindow(windowModule{
		Name: "messaging", Show: notPropertyBuild,
		Nav:   []navLink{{Key: "messages", Label: "Messages", Href: "/messages", Count: messagesUnread}},
		Match: prefixMatch("/messages"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.messagingRoutes(w, r) },
	})
}

// unreadAPI is the one call the nav badge makes.
type unreadAPI interface {
	UnreadConversations(ctx context.Context) (int, error)
}

// messagesUnreadWait bounds the badge's call, since every page asks it.
const messagesUnreadWait = 2 * time.Second

// messagesUnread is the Messages link's count: conversations with a
// customer message this staff member has not read. No messaging on the
// server, an error or a slow answer shows no count.
func messagesUnread(h *liveHandler, r *http.Request) int {
	u, ok := h.api.(unreadAPI)
	if !ok {
		return 0
	}
	ctx, cancel := context.WithTimeout(r.Context(), messagesUnreadWait)
	defer cancel()
	n, err := u.UnreadConversations(ctx)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
