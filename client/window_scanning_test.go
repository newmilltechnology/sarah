//go:build !assembly || m_scanning

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// standInReader answers as the reader service does (newmill-reader
// service.py), for invented pages only. No test reaches a real scanner.
type standInReader struct {
	mu    sync.Mutex
	key   string
	pages map[string]bool // sha256 -> read
	names []string
	seen  [][]byte
}

func (s *standInReader) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+s.key {
		w.WriteHeader(401)
		io.WriteString(w, `{"refused": "not a known device"}`)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/reader/v1/")
	switch {
	case r.Method == "GET" && rest == "hold":
		io.WriteString(w, `{"hold": false}`)
	case r.Method == "POST" && rest == "pages":
		b, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(b)
		sha := hex.EncodeToString(sum[:])
		if r.URL.Query().Get("sha256") != sha {
			w.WriteHeader(400)
			return
		}
		s.names = append(s.names, r.URL.Query().Get("name"))
		s.seen = append(s.seen, b)
		s.pages[sha] = false
		w.WriteHeader(202)
	case r.Method == "GET" && strings.HasPrefix(rest, "text/"):
		read, ok := s.pages[strings.TrimPrefix(rest, "text/")]
		switch {
		case !ok:
			w.WriteHeader(404)
		case !read:
			w.WriteHeader(202)
		default:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "Page 1 of 1\nSYNTH Example Co <invoice> 0001\n")
		}
	case r.Method == "DELETE" && strings.HasPrefix(rest, "bundles/"):
		sha := strings.TrimPrefix(rest, "bundles/")
		if _, ok := s.pages[sha]; !ok {
			w.WriteHeader(404)
			return
		}
		delete(s.pages, sha)
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

func scannerSetup(t *testing.T) (*liveHandler, *standInReader, url.Values) {
	t.Helper()
	readerConn = readerState{}
	t.Cleanup(func() { readerConn = readerState{} })
	s := &standInReader{key: strings.Repeat("5e", 32), pages: map[string]bool{}}
	srv := httptest.NewTLSServer(s)
	t.Cleanup(srv.Close)
	pin := sha256.Sum256(srv.Certificate().Raw)
	h, _ := signedIn(t, "admin")
	return h, s, url.Values{"address": {srv.URL + "/reader/v1/"}, "cert": {hex.EncodeToString(pin[:])}, "key": {s.key}}
}

func sendFile(h http.Handler, path, name string, data []byte) *httptest.ResponseRecorder {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, path, &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestScannerFlow(t *testing.T) {
	h, s, conn := scannerSetup(t)
	if body := send(h, http.MethodGet, "/scanner", nil).Body.String(); !strings.Contains(body, `action="/scanner/connect"`) {
		t.Fatal("no connect form")
	}
	if rec := send(h, http.MethodPost, "/scanner/connect", conn); rec.Header().Get("Location") != "/scanner?notice=connected" {
		t.Fatalf("connect went to %q", rec.Header().Get("Location"))
	}
	body := send(h, http.MethodGet, "/scanner", nil).Body.String()
	if strings.Contains(body, conn.Get("key")) || strings.Contains(body, conn.Get("cert")) {
		t.Fatal("the page shows the key or the fingerprint")
	}
	if !strings.Contains(body, `action="/scanner/send"`) {
		t.Fatal("no send form once connected")
	}

	page := append([]byte("%PDF-1.7\n"), []byte("SYNTH invented page")...)
	sum := sha256.Sum256(page)
	sha := hex.EncodeToString(sum[:])
	rec := sendFile(h, "/scanner/send", "SYNTH Avery Quill intake.pdf", page)
	if rec.Header().Get("Location") != "/scanner/page/"+sha+"?notice=sent" {
		t.Fatalf("send went to %q: %s", rec.Header().Get("Location"), rec.Body.String())
	}
	if len(s.names) != 1 || s.names[0] != "scan-"+sha[:12]+".pdf" || !bytes.Equal(s.seen[0], page) {
		t.Fatalf("the scanner got name %v", s.names)
	}
	if body := send(h, http.MethodGet, "/scanner/page/"+sha, nil).Body.String(); !strings.Contains(body, "still reading") {
		t.Fatal("no waiting notice")
	}
	s.mu.Lock()
	s.pages[sha] = true
	s.mu.Unlock()
	body = send(h, http.MethodGet, "/scanner/page/"+sha, nil).Body.String()
	if !strings.Contains(body, "SYNTH Example Co &lt;invoice&gt; 0001") || !strings.Contains(body, "SYNTH Avery Quill intake.pdf") {
		t.Fatalf("text not shown, or not escaped:\n%s", body)
	}
	if rec := send(h, http.MethodPost, "/scanner/page/"+sha+"/remove", url.Values{}); rec.Header().Get("Location") != "/scanner?notice=removed" {
		t.Fatalf("remove went to %q", rec.Header().Get("Location"))
	}
	if len(s.pages) != 0 {
		t.Fatal("the scanner still holds the page")
	}
	if rec := send(h, http.MethodGet, "/scanner/page/"+sha, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("a removed page still shows: %d", rec.Code)
	}
}

func TestScannerRefusals(t *testing.T) {
	h, _, conn := scannerSetup(t)
	if rec := sendFile(h, "/scanner/send", "a.pdf", []byte("%PDF-x")); rec.Header().Get("Location") != "/scanner?error=notconn" {
		t.Fatalf("sent while not connected: %q", rec.Header().Get("Location"))
	}
	bad := url.Values{"address": conn["address"], "cert": {strings.Repeat("00", 32)}, "key": conn["key"]}
	if rec := send(h, http.MethodPost, "/scanner/connect", bad); rec.Header().Get("Location") != "/scanner?error=cert" {
		t.Fatalf("a wrong certificate went to %q", rec.Header().Get("Location"))
	}
	wrongKey := url.Values{"address": conn["address"], "cert": conn["cert"], "key": {strings.Repeat("ab", 32)}}
	if rec := send(h, http.MethodPost, "/scanner/connect", wrongKey); rec.Header().Get("Location") != "/scanner?error=refused" {
		t.Fatalf("a wrong key went to %q", rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/scanner/connect", url.Values{"address": {"http://x/reader/v1/"}, "cert": conn["cert"], "key": conn["key"]}); rec.Header().Get("Location") != "/scanner?error=badconfig" {
		t.Fatal("plain http accepted")
	}
	send(h, http.MethodPost, "/scanner/connect", conn)
	if rec := sendFile(h, "/scanner/send", "a.txt", []byte("SYNTH plain text")); rec.Header().Get("Location") != "/scanner?error=format" {
		t.Fatalf("a text file went to %q", rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodGet, "/scanner/page/"+strings.Repeat("a", 64), nil); rec.Code != http.StatusNotFound {
		t.Fatal("a page not sent this sign-in was shown")
	}
}

// The connection ends with the sign-in: after a sign-out and a new
// sign-in the key must be typed again.
func TestScannerForgetsOnSignOut(t *testing.T) {
	h, _, conn := scannerSetup(t)
	send(h, http.MethodPost, "/scanner/connect", conn)
	send(h, http.MethodPost, "/signout", url.Values{})
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 5, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}})
	if body := send(h, http.MethodGet, "/scanner", nil).Body.String(); !strings.Contains(body, `action="/scanner/connect"`) {
		t.Fatal("the scanner connection outlived the sign-in")
	}
	readerConn.mu.Lock()
	defer readerConn.mu.Unlock()
	if readerConn.client != nil {
		t.Fatal("the old sign-in's client is still held")
	}
}

func TestScannerNotInClinicBuild(t *testing.T) {
	h, _, _ := scannerSetup(t)
	h.mu.Lock()
	h.me.Build = "clinic"
	h.mu.Unlock()
	if rec := send(h, http.MethodGet, "/scanner", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("the scanner page showed in a clinic build: %d", rec.Code)
	}
	for _, l := range navFor(h.me) {
		if l.Key == "scanner" {
			t.Fatal("the scanner link showed in a clinic build")
		}
	}
}

// A real page is far over the window's 4 KB form limit: POST /scanner/send
// takes up to the scanner's 64 MB.
func TestScannerSendsALargePage(t *testing.T) {
	h, s, conn := scannerSetup(t)
	send(h, http.MethodPost, "/scanner/connect", conn)
	page := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("SYNTH"), 2<<20/5)...)
	if rec := sendFile(h, "/scanner/send", "big.png", page); !strings.HasPrefix(rec.Header().Get("Location"), "/scanner/page/") {
		t.Fatalf("a 2 MB page went to %q", rec.Header().Get("Location"))
	}
	if len(s.seen) != 1 || !bytes.Equal(s.seen[0], page) {
		t.Fatal("the scanner did not get the whole page")
	}
}
