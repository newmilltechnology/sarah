//go:build !assembly || m_scanning

package main

// The scanner page: Bedstone's window operating New Mill's scan reader on a
// server (Nicky, 2026-11-23: "All Bedstone needs to have is a UI that
// operates our Scanner that will live on a server."). The window talks to
// the reader directly through client/readerclient; Bedstone's own server is
// not involved and nothing is kept: no table, no file, no log. The reader's
// address, pinned certificate and this device's key are typed in after
// sign-in and held in memory only until sign-out or the lock (core,
// 2026-11-23, until a key store is approved). Invented pages only.
//
// Not shown in a clinic build: clinic paper does not go to our server
// (000184 D288).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"newmill-platform/client/coreclient"
	"newmill-platform/client/readerclient"
)

// scanFormLimit bounds the page form: one file at the reader's limit, plus
// the form's own bytes. ServeHTTP must apply it to POST /scanner/send.
const scanFormLimit = readerclient.MaxPage + 64<<10

const scanTimeout = 30 * time.Second

// readerPage is a page sent this sign-in and not yet removed from the reader.
type readerPage struct {
	SHA   string
	Label string // what the user picked, shown here only; never sent
	Sent  time.Time
}

// readerState is the reader connection of one sign-in.
type readerState struct {
	mu     sync.Mutex
	owner  string    // the signed-in user
	since  time.Time // that sign-in's start
	client *readerclient.Client
	addr   string
	pages  []readerPage
}

var readerConn readerState

// newReaderClient makes a reader client; tests replace it.
var newReaderClient = readerclient.New

// current returns the connection of this sign-in, dropping one left from
// another sign-in (sign-out and the lock end a sign-in).
func (s *readerState) current(h *liveHandler) (*readerclient.Client, string, []readerPage) {
	h.mu.Lock()
	user, since, phase := h.me.UserID, h.signedInAt, h.phase
	h.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if phase != liveSignedIn || s.owner != user || !s.since.Equal(since) {
		s.client, s.addr, s.pages, s.owner, s.since = nil, "", nil, user, since
	}
	return s.client, s.addr, append([]readerPage(nil), s.pages...)
}

func (s *readerState) set(c *readerclient.Client, addr string) {
	s.mu.Lock()
	s.client, s.addr = c, addr
	if c == nil {
		s.pages = nil
	}
	s.mu.Unlock()
}

func (s *readerState) add(p readerPage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.pages {
		if x.SHA == p.SHA {
			return
		}
	}
	s.pages = append(s.pages, p)
}

func (s *readerState) drop(sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.pages {
		if x.SHA == sha {
			s.pages = append(s.pages[:i], s.pages[i+1:]...)
			return
		}
	}
}

func (s *readerState) has(sha string) (readerPage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.pages {
		if x.SHA == sha {
			return x, true
		}
	}
	return readerPage{}, false
}

// scannerShown keeps the page out of a clinic build (000184 D288).
func scannerShown(me coreclient.Me) bool { return me.Build != "clinic" }

func init() {
	registerWindow(windowModule{
		Name: "scanning", Show: scannerShown,
		Nav:   []navLink{{Key: "scanner", Label: "Scanner", Href: "/scanner"}},
		Match: prefixMatch("/scanner"),
		Serve: func(h *liveHandler, w http.ResponseWriter, r *http.Request) { h.scannerRoutes(w, r) },
		BodyLimit: func(path string) int64 {
			if path == "/scanner/send" {
				return scanFormLimit
			}
			return 0
		},
	})
	livePages["scanner"] = scannerPage
	livePages["scanner_page"] = scannerOnePage
}

var scanMessages = map[string]string{
	"connected":   "Connected to the scanner.",
	"sent":        "Sent. The scanner is reading it.",
	"removed":     "Removed from the scanner.",
	"badconfig":   "Check the address (https://...:port/reader/v1/), the certificate fingerprint and the key: each fingerprint and key is 64 characters, 0-9 and a-f.",
	"unreachable": "The scanner did not answer. Check the address and that the scanner is running.",
	"cert":        "The scanner's certificate is not the one you entered. Nothing was sent.",
	"refused":     "The scanner refused that. Check the device key.",
	"too_large":   "That file is over 64 MB.",
	"not_known":   "The scanner no longer has that page.",
	"bad_answer":  "The scanner gave an answer Bedstone does not understand.",
	"nofile":      "Choose a file.",
	"format":      "The scanner reads PDF, JPEG, PNG and TIFF files.",
	"notconn":     "Connect to the scanner first.",
}

func scanErr(err error) string {
	if c := readerclient.CodeOf(err); c != "" {
		return string(c)
	}
	return "unreachable"
}

var scanSHAPath = regexp.MustCompile(`^/scanner/page/([0-9a-f]{64})(/remove)?$`)

// scannerRoutes serves /scanner and below.
func (h *liveHandler) scannerRoutes(w http.ResponseWriter, r *http.Request) {
	_, me := h.state()
	if !scannerShown(me) {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	path, post := r.URL.Path, r.Method == http.MethodPost
	switch {
	case path == "/scanner" && !post:
		h.scannerHome(w, r, me)
	case path == "/scanner/connect" && post:
		h.scannerConnect(w, r)
	case path == "/scanner/disconnect" && post:
		readerConn.current(h)
		readerConn.set(nil, "")
		redirect(w, "/scanner")
	case path == "/scanner/send" && post:
		h.scannerSend(w, r)
	default:
		m := scanSHAPath.FindStringSubmatch(path)
		switch {
		case m != nil && m[2] == "" && !post:
			h.scannerOne(w, r, me, m[1])
		case m != nil && m[2] != "" && post:
			h.scannerRemove(w, r, m[1])
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	}
}

type scannerView struct {
	Connected bool
	Addr      string
	Held      bool
	Pages     []readerPage
}

func (h *liveHandler) scannerHome(w http.ResponseWriter, r *http.Request, me coreclient.Me) {
	c, addr, pages := readerConn.current(h)
	q := r.URL.Query()
	v := scannerView{Connected: c != nil, Addr: addr, Pages: pages}
	errMsg := scanMessages[q.Get("error")]
	if c != nil {
		ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
		defer cancel()
		held, err := c.Hold(ctx)
		if err != nil && errMsg == "" {
			errMsg = scanMessages[scanErr(err)]
		}
		v.Held = held
	}
	h.render(w, r, "scanner", pageView{Title: "Scanner", Me: me, Nav: "scanner", Notice: scanMessages[q.Get("notice")], Error: errMsg, Data: &v})
}

func (h *liveHandler) scannerConnect(w http.ResponseWriter, r *http.Request) {
	readerConn.current(h)
	cfg := readerclient.Config{
		BaseURL:    strings.TrimSpace(r.PostFormValue("address")),
		CertSHA256: strings.ToLower(strings.ReplaceAll(strings.TrimSpace(r.PostFormValue("cert")), ":", "")),
		Key:        strings.ToLower(strings.TrimSpace(r.PostFormValue("key"))),
	}
	c, err := newReaderClient(cfg)
	if err != nil {
		redirect(w, "/scanner?error=badconfig")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	if _, err := c.Hold(ctx); err != nil {
		redirect(w, "/scanner?error="+scanErr(err))
		return
	}
	readerConn.set(c, cfg.BaseURL)
	redirect(w, "/scanner?notice=connected")
}

// scanType names a file by its first bytes; the scanner is sent only this
// neutral name, never the user's.
func scanType(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return "jpg"
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(b, []byte("II*\x00")), bytes.HasPrefix(b, []byte("MM\x00*")):
		return "tif"
	}
	return ""
}

func (h *liveHandler) scannerSend(w http.ResponseWriter, r *http.Request) {
	c, _, _ := readerConn.current(h)
	if c == nil {
		redirect(w, "/scanner?error=notconn")
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	var data []byte
	var label string
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			redirect(w, "/scanner?error=too_large")
			return
		}
		if part.FormName() != "file" || data != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(part, readerclient.MaxPage+1))
		if err != nil || len(b) > readerclient.MaxPage {
			redirect(w, "/scanner?error=too_large")
			return
		}
		data, label = b, part.FileName()
	}
	if len(data) == 0 {
		redirect(w, "/scanner?error=nofile")
		return
	}
	ext := scanType(data)
	if ext == "" {
		redirect(w, "/scanner?error=format")
		return
	}
	sha := readerclient.SHA256(data)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, err := c.Post(ctx, "scan-"+sha[:12]+"."+ext, data); err != nil {
		redirect(w, "/scanner?error="+scanErr(err))
		return
	}
	if len([]rune(label)) > 120 {
		label = string([]rune(label)[:120])
	}
	if label == "" {
		label = "page " + sha[:12]
	}
	readerConn.add(readerPage{SHA: sha, Label: label, Sent: h.clock()})
	redirect(w, "/scanner/page/"+sha+"?notice=sent")
}

type scannerOneView struct {
	Page  readerPage
	Ready bool
	Text  string
}

func (h *liveHandler) scannerOne(w http.ResponseWriter, r *http.Request, me coreclient.Me, sha string) {
	c, _, _ := readerConn.current(h)
	if c == nil {
		redirect(w, "/scanner?error=notconn")
		return
	}
	p, ok := readerConn.has(sha)
	if !ok {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	text, ready, err := c.Text(ctx, sha)
	v := scannerOneView{Page: p, Ready: ready, Text: text}
	errMsg := scanMessages[r.URL.Query().Get("error")]
	if err != nil {
		errMsg = scanMessages[scanErr(err)]
	}
	h.render(w, r, "scanner_page", pageView{Title: "Scanned page", Me: me, Nav: "scanner",
		Notice: scanMessages[r.URL.Query().Get("notice")], Error: errMsg, Data: &v})
}

func (h *liveHandler) scannerRemove(w http.ResponseWriter, r *http.Request, sha string) {
	c, _, _ := readerConn.current(h)
	if c == nil {
		redirect(w, "/scanner?error=notconn")
		return
	}
	if _, ok := readerConn.has(sha); !ok {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()
	if err := c.Forget(ctx, sha); err != nil {
		redirect(w, "/scanner/page/"+sha+"?error="+scanErr(err))
		return
	}
	readerConn.drop(sha)
	redirect(w, "/scanner?notice=removed")
}

const scannerPage = `{{define "content"}}{{$d := .Data}}<h1>Scanner</h1>
<p class="hint">Send a page to New Mill's scanner and read back its text. Invented pages only. Bedstone keeps nothing: remove each page from the scanner when you are done.</p>
{{if $d.Connected}}<section class="panel">
  <dl class="details"><dt>Scanner</dt><dd>{{$d.Addr}}</dd><dt>State</dt><dd>{{if $d.Held}}Paused: pages wait until it is resumed{{else}}Reading{{end}}</dd></dl>
  <form class="record" method="post" action="/scanner/send" enctype="multipart/form-data">
    <label>Page file (PDF, JPEG, PNG or TIFF, up to 64 MB) <input type="file" name="file" accept=".pdf,.jpg,.jpeg,.png,.tif,.tiff" required></label>
    <button type="submit">Send to the scanner</button>
  </form>
  <form class="inline" method="post" action="/scanner/disconnect"><button type="submit">Disconnect</button></form>
</section>
<h2>Pages on the scanner</h2>
<table><thead><tr><th>Page</th><th>Sent</th><th></th></tr></thead><tbody>
{{range $d.Pages}}<tr><td><a href="/scanner/page/{{.SHA}}">{{.Label}}</a></td><td>{{stamp .Sent}}</td>
  <td><form class="inline" method="post" action="/scanner/page/{{.SHA}}/remove"><button type="submit">Remove</button></form></td></tr>
{{else}}<tr><td colspan="3" class="empty">None sent this sign-in.</td></tr>{{end}}
</tbody></table>
{{else}}<section class="panel">
  <h2>Connect</h2>
  <p class="hint">Held for this sign-in only, never saved. You need the scanner's address, its certificate fingerprint and this computer's device key.</p>
  <form class="record" method="post" action="/scanner/connect" autocomplete="off">
    <label>Address <input name="address" placeholder="https://readerConn.example:8443/reader/v1/" required></label>
    <label>Certificate fingerprint (SHA-256) <input name="cert" required></label>
    <label>Device key <input name="key" type="password" required></label>
    <button type="submit">Connect</button>
  </form>
</section>{{end}}{{end}}`

const scannerOnePage = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/scanner">Scanner</a></div>
<h1>{{$d.Page.Label}}</h1>
{{if $d.Ready}}<pre class="scan-text">{{$d.Text}}</pre>
{{else}}<p class="notice">The scanner is still reading this page. <a href="/scanner/page/{{$d.Page.SHA}}">Check again</a></p>{{end}}
<form class="inline" method="post" action="/scanner/page/{{$d.Page.SHA}}/remove"><button type="submit">Remove from the scanner</button></form>{{end}}`
