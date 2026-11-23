package readerclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// standIn answers as the reader service's service.py does, for synthetic
// pages only. No test reaches a real reader.
type standIn struct {
	mu    sync.Mutex
	key   string
	admin string
	pages map[string]bool // sha -> read
	hold  bool
	auths []string
}

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	refuse := func(status int, why string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"refused": %q}`, why)
	}
	auth := r.Header.Get("Authorization")
	s.auths = append(s.auths, auth)
	if auth != "Bearer "+s.key && auth != "Bearer "+s.admin {
		refuse(401, "not a known device")
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/reader/v1/")
	if !ok {
		refuse(404, "no such call")
		return
	}
	switch {
	case r.Method == "POST" && rest == "pages":
		body, _ := io.ReadAll(r.Body)
		sha := r.URL.Query().Get("sha256")
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != sha || r.URL.Query().Get("name") == "" {
			refuse(400, "the page's bytes do not match its sha256")
			return
		}
		if read, ok := s.pages[sha]; ok && read {
			w.WriteHeader(200)
			return
		}
		s.pages[sha] = false
		w.WriteHeader(202)
	case r.Method == "GET" && rest == "hold":
		fmt.Fprintf(w, `{"hold": %v}`, s.hold)
	case r.Method == "GET" && strings.HasPrefix(rest, "text/"):
		sha := strings.TrimPrefix(rest, "text/")
		read, ok := s.pages[sha]
		switch {
		case !ok:
			refuse(404, "page not known")
		case !read:
			w.WriteHeader(202)
		default:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "Page 1 of 1\nSYNTH invoice 0001\n")
		}
	case r.Method == "DELETE" && strings.HasPrefix(rest, "bundles/"):
		sha := strings.TrimPrefix(rest, "bundles/")
		if _, ok := s.pages[sha]; !ok {
			refuse(404, "page not known")
			return
		}
		delete(s.pages, sha)
		w.WriteHeader(204)
	default:
		refuse(404, "no such call")
	}
}

func rep64(b byte) string { return strings.Repeat(hex.EncodeToString([]byte{b}), 32) }

func setup(t *testing.T) (*standIn, *httptest.Server, Config) {
	t.Helper()
	s := &standIn{key: rep64(0x1a), admin: rep64(0x2b), pages: map[string]bool{}}
	srv := httptest.NewTLSServer(s)
	t.Cleanup(srv.Close)
	pin := sha256.Sum256(srv.Certificate().Raw)
	return s, srv, Config{BaseURL: srv.URL + "/reader/v1/", CertSHA256: hex.EncodeToString(pin[:]), Key: s.key}
}

func TestRoundTrip(t *testing.T) {
	s, _, cfg := setup(t)
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page := []byte("SYNTH page bytes")
	st, err := c.Post(ctx, "8f1c2a7e-0000-4000-8000-000000000001.pdf", page)
	if err != nil || st != Queued {
		t.Fatalf("post: %v %v", st, err)
	}
	sha := SHA256(page)
	if _, ready, err := c.Text(ctx, sha); err != nil || ready {
		t.Fatalf("text while reading: %v %v", ready, err)
	}
	s.mu.Lock()
	s.pages[sha] = true
	s.mu.Unlock()
	if st, err := c.Post(ctx, "x.pdf", page); err != nil || st != AlreadyRead {
		t.Fatalf("post again: %v %v", st, err)
	}
	text, ready, err := c.Text(ctx, sha)
	if err != nil || !ready || !strings.HasPrefix(text, "Page 1 of 1\n") {
		t.Fatalf("text: %q %v %v", text, ready, err)
	}
	if err := c.Forget(ctx, sha); err != nil {
		t.Fatal(err)
	}
	if err := c.Forget(ctx, sha); err != nil {
		t.Fatalf("forget twice: 404 is success, got %v", err)
	}
	if _, _, err := c.Text(ctx, sha); CodeOf(err) != NotKnown {
		t.Fatalf("text after forget: %v", err)
	}
	if h, err := c.Hold(ctx); err != nil || h {
		t.Fatalf("hold: %v %v", h, err)
	}
	for _, a := range s.auths {
		if a != "Bearer "+cfg.Key {
			t.Fatalf("authorization header not the device key")
		}
	}
}

func TestWrongCertificateRefused(t *testing.T) {
	_, _, cfg := setup(t)
	cfg.CertSHA256 = rep64(0x00)
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hold(context.Background()); CodeOf(err) != BadCert {
		t.Fatalf("want cert, got %v", err)
	}
}

func TestWrongKeyRefused(t *testing.T) {
	_, _, cfg := setup(t)
	cfg.Key = rep64(0x3c)
	c, _ := New(cfg)
	_, err := c.Post(context.Background(), "a.pdf", []byte("SYNTH"))
	if CodeOf(err) != Refused {
		t.Fatalf("want refused, got %v", err)
	}
	if strings.Contains(err.Error(), cfg.Key) || strings.Contains(err.Error(), "known device") {
		t.Fatalf("error carries the key or the reader's words: %v", err)
	}
}

func TestConfigChecks(t *testing.T) {
	good := Config{BaseURL: "https://reader.lan:8443/reader/v1/", CertSHA256: rep64(1), Key: rep64(2)}
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	bad := []Config{
		{BaseURL: "http://reader.lan:8443/reader/v1/", CertSHA256: rep64(1), Key: rep64(2)},
		{BaseURL: "https://reader.lan:8443/other/", CertSHA256: rep64(1), Key: rep64(2)},
		{BaseURL: "https://u:p@reader.lan/reader/v1/", CertSHA256: rep64(1), Key: rep64(2)},
		{BaseURL: good.BaseURL, CertSHA256: "ABC", Key: rep64(2)},
		{BaseURL: good.BaseURL, CertSHA256: rep64(1), Key: strings.ToUpper(rep64(0xab))},
	}
	for i, cfg := range bad {
		if _, err := New(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("bad config %d accepted", i)
		}
	}
	c, _ := New(good)
	for _, s := range []string{good.String(), fmt.Sprintf("%v %+v %#v", good, good, good), c.String(), fmt.Sprintf("%v", c)} {
		if strings.Contains(s, good.Key) {
			t.Fatalf("key shown: %s", s)
		}
	}
}

func TestLocalRefusals(t *testing.T) {
	c, _ := New(Config{BaseURL: "https://reader.lan/reader/v1/", CertSHA256: rep64(1), Key: rep64(2)})
	ctx := context.Background()
	if _, err := c.Post(ctx, "a.pdf", make([]byte, MaxPage+1)); CodeOf(err) != TooLarge {
		t.Fatalf("too large: %v", err)
	}
	for _, n := range []string{"", ".hidden", "~tmp", "a/b", "a.part", "end.", "end ", strings.Repeat("a", 201)} {
		if GoodName(n) {
			t.Errorf("name %q passed", n)
		}
	}
	if !GoodName("8f1c2a7e-0000-4000-8000-000000000001.pdf") {
		t.Fatal("a document id name failed")
	}
	if _, _, err := c.Text(ctx, "not-a-sha"); CodeOf(err) != Refused {
		t.Fatal("bad sha sent")
	}
}
