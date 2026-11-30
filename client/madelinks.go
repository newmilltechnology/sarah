package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"

	"newmill-platform/client/coreclient"
)

// The one-time links a page makes (the forms module's sign links, and any
// other link through the portal): held in this window process between the
// post that made one and the one page that shows it, and the words for a
// server that cannot open them. Core: every build's sign-out forgets them.

// portalLinksOff is the page's text when the server runs the portal's
// staff side but not its public pages, so a link made could not open.
const portalLinksOff = "The portal's public pages are off on this server, so a link made now could not open. When they run, links can be made here."

// portalLinksOffErr reports whether err is the server's portal_off answer
// to making a link.
func portalLinksOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusServiceUnavailable && api.Code == "portal_off"
}

type madeLink struct {
	Address string
	Expires string
	LinkID  string
	// Gone is set when the page was asked for a made link that has already
	// been shown, has expired or was never held: the page says so quietly.
	Gone bool
}

// A made link's address waits here, in this window process's memory only,
// between the POST that made it and the one GET that shows it (post,
// redirect, get). The redirect carries a random one-time id, never the
// address. The first GET takes it out; one never shown expires.
const madeLinkTTL = 2 * time.Minute

type heldLink struct {
	owner    *liveHandler
	userID   string
	clientID string
	link     madeLink
	expires  time.Time
}

var (
	madeMu   sync.Mutex
	madeHeld = map[string]heldLink{}
)

// sweepMadeLinks drops expired entries; madeMu must be held.
func sweepMadeLinks(now time.Time) {
	for id, e := range madeHeld {
		if !now.Before(e.expires) {
			delete(madeHeld, id)
		}
	}
}

// holdMadeLink keeps link for one showing and returns its one-time id.
func (h *liveHandler) holdMadeLink(userID, clientID string, link madeLink) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	now := h.clock()
	madeMu.Lock()
	defer madeMu.Unlock()
	sweepMadeLinks(now)
	madeHeld[id] = heldLink{owner: h, userID: userID, clientID: clientID, link: link, expires: now.Add(madeLinkTTL)}
	return id, nil
}

// takeMadeLink returns the link held under id for this window, signed-in
// user and client, and forgets it. An id given but not held (shown already,
// expired, never made) gives the quiet note and no address; no id gives nil.
func (h *liveHandler) takeMadeLink(id, clientID string) *madeLink {
	if id == "" {
		return nil
	}
	gone := &madeLink{Gone: true}
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
		return gone
	}
	_, me := h.state()
	now := h.clock()
	madeMu.Lock()
	defer madeMu.Unlock()
	sweepMadeLinks(now)
	e, ok := madeHeld[id]
	if !ok || e.owner != h {
		return gone
	}
	delete(madeHeld, id)
	if e.userID != me.UserID || e.clientID != clientID {
		return gone
	}
	link := e.link
	return &link
}

// statePill is the existing pill colour for a link's state.
func statePill(state string) string {
	switch state {
	case "open":
		return "active"
	case "used":
		return "confirmed"
	default:
		return "archived"
	}
}

// forgetMadeLinks drops every link held for this window, so one made
// before a sign-out or lock is never shown to whoever signs in next.
func (h *liveHandler) forgetMadeLinks() {
	madeMu.Lock()
	defer madeMu.Unlock()
	for id, e := range madeHeld {
		if e.owner == h {
			delete(madeHeld, id)
		}
	}
}
