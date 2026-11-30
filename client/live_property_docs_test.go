//go:build !assembly || m_property

package main

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"newmill-platform/client/coreclient"
)

const (
	fakeDoc    = "6c6c6c6c-0000-4000-8000-0000000000d1"
	fakeUpload = "6c6c6c6c-0000-4000-8000-0000000000d2"
)

func (p *propertyFake) PropertyDocuments(ctx context.Context, ownerType, ownerID string) ([]coreclient.PropertyDocument, error) {
	return []coreclient.PropertyDocument{
		{ID: fakeDoc, OwnerType: ownerType, OwnerID: ownerID, Title: "SYNTH <signed> lease", Kind: "lease", ContentType: "application/pdf",
			Size: 2_516_582, CreatedAt: "2026-11-20T22:00:00Z", UploadID: fakeUpload},
		{ID: "old", OwnerType: ownerType, OwnerID: ownerID, Title: "SYNTH note", Kind: "other", ContentType: "text/plain", Size: 900, CreatedAt: "2026-11-19T22:00:00Z"},
	}, nil
}
func (p *propertyFake) GetPropertyDocument(ctx context.Context, id string) (coreclient.PropertyDocument, error) {
	docs, _ := p.PropertyDocuments(ctx, "lease", fakeLease)
	for _, d := range docs {
		if d.ID == id {
			return d, nil
		}
	}
	return coreclient.PropertyDocument{}, &coreclient.APIError{Status: 404, Code: "not_found"}
}
func (p *propertyFake) UploadPropertyDocument(ctx context.Context, ownerType, ownerID, title, kind, contentType string, data []byte) (coreclient.PropertyDocument, error) {
	pages := strconv.Itoa(bytes.Count(data, []byte("/Type /Page ")))
	p.log("doc:" + ownerType + ":" + ownerID + ":" + title + ":" + kind + ":" + contentType + ":" + string(data[:5]) + ":" + pages)
	return coreclient.PropertyDocument{ID: fakeDoc}, nil
}
func (p *propertyFake) OpenUpload(ctx context.Context, id string) (string, io.ReadCloser, error) {
	p.log("open:" + id)
	return "application/pdf", io.NopCloser(strings.NewReader("%PDF-1.4 SYNTH")), nil
}

// sendParts posts a multipart form: fields, then files under "pages".
func sendParts(h http.Handler, path string, fields map[string]string, pages ...[]byte) *httptest.ResponseRecorder {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for i, pg := range pages {
		fw, _ := mw.CreateFormFile("pages", "page"+strconv.Itoa(i)+".jpg")
		_, _ = fw.Write(pg)
	}
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, path, &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLeaseDocumentsPage(t *testing.T) {
	h, p := signedInProperty(t, "admin")
	base := "/property/leases/" + fakeLease + "/documents"
	if body := send(h, http.MethodGet, "/property/leases/"+fakeLease, nil).Body.String(); !strings.Contains(body, `href="`+base+`"`) {
		t.Error("lease page has no documents link")
	}
	body := send(h, http.MethodGet, base, nil).Body.String()
	for _, want := range []string{"Lease documents", "SYNTH &lt;signed&gt; lease", "2.4 MB", "2026-11-20", `href="` + base + "/" + fakeDoc + `"`,
		"Scan a signed lease", `enctype="multipart/form-data"`, "location and other camera details are not kept"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, base+"/old") {
		t.Error("an inline document offered to open")
	}

	// Two page photos become one two-page PDF on the lease.
	page := jpegOf(t, halves(40, 60))
	rec := sendParts(h, base, map[string]string{"title": "SYNTH signed lease", "kind": "lease"}, page, page)
	if rec.Header().Get("Location") != base+"?notice=filed" || last(p.calls) != "doc:lease:"+fakeLease+":SYNTH signed lease:lease:application/pdf:%PDF-:2" {
		t.Fatalf("scan %q %q", rec.Header().Get("Location"), last(p.calls))
	}
	// A PDF goes as it is; mixing, nothing, a non-photo and no title are refused.
	pdf := []byte("%PDF-1.7 SYNTH made elsewhere")
	sendParts(h, base, map[string]string{"title": "SYNTH lease", "kind": "lease"}, pdf)
	if !strings.HasPrefix(last(p.calls), "doc:lease:"+fakeLease+":SYNTH lease:lease:application/pdf:%PDF-") {
		t.Errorf("pdf %q", last(p.calls))
	}
	n := len(p.calls)
	for want, parts := range map[string][][]byte{"mixed": {page, pdf}, "nofile": {}, "format": {[]byte("SYNTH not a photo")}} {
		if rec := sendParts(h, base, map[string]string{"title": "SYNTH x", "kind": "lease"}, parts...); rec.Header().Get("Location") != base+"?error="+want {
			t.Errorf("%s went to %q", want, rec.Header().Get("Location"))
		}
	}
	if rec := sendParts(h, base, map[string]string{"title": " ", "kind": "lease"}, page); rec.Header().Get("Location") != base+"?error=invalid" {
		t.Errorf("no title went to %q", rec.Header().Get("Location"))
	}
	if len(p.calls) != n {
		t.Error("a refused scan reached the server")
	}
	if body := send(h, http.MethodGet, base+"?error=format", nil).Body.String(); !strings.Contains(body, "Most Compatible") {
		t.Error("format message not shown")
	}

	// Opening streams the file as its own type, never as a page.
	rec = send(h, http.MethodGet, base+"/"+fakeDoc, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Body.String() != "%PDF-1.4 SYNTH" || last(p.calls) != "open:"+fakeUpload {
		t.Errorf("open %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := send(h, http.MethodGet, base+"/old", nil); rec.Code != 404 {
		t.Errorf("inline document opened %d", rec.Code)
	}
	if rec := send(h, http.MethodGet, "/property/leases/other/documents/"+fakeDoc, nil); rec.Code != 404 {
		t.Errorf("document opened under another lease %d", rec.Code)
	}
}

// The front desk sees the documents but not the scanner.
func TestLeaseDocumentsDesk(t *testing.T) {
	h, _ := signedInProperty(t, "front_desk")
	body := send(h, http.MethodGet, "/property/leases/"+fakeLease+"/documents", nil).Body.String()
	if !strings.Contains(body, "SYNTH &lt;signed&gt; lease") || strings.Contains(body, "Scan a signed lease") {
		t.Error("desk view wrong")
	}
}
