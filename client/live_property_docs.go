//go:build !assembly || m_property

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"newmill-platform/client/coreclient"
)

// A lease's documents, and the administrator's scanner: photos of the
// signed pages, taken on a phone and copied to this computer, become one
// PDF filed on the lease over the core's upload path. A PDF made
// elsewhere may be filed as it is.

// propertyDocsAPI is what the documents page asks of the server.
type propertyDocsAPI interface {
	PropertyDocuments(ctx context.Context, ownerType, ownerID string) ([]coreclient.PropertyDocument, error)
	GetPropertyDocument(ctx context.Context, id string) (coreclient.PropertyDocument, error)
	UploadPropertyDocument(ctx context.Context, ownerType, ownerID, title, kind, contentType string, data []byte) (coreclient.PropertyDocument, error)
	OpenUpload(ctx context.Context, id string) (string, io.ReadCloser, error)
}

var _ propertyDocsAPI = (*coreclient.Client)(nil)

// docsFormLimit bounds one scan's form: scanMaxPages phone photos.
const docsFormLimit = 160 << 20

var docsMessages = map[string]string{
	"filed":   "Filed on the lease as one PDF.",
	"nofile":  "Choose the page photos, or one PDF.",
	"mixed":   "Choose either page photos or one PDF, not both.",
	"format":  "A page is not a JPEG or PNG photo. On an iPhone, set Camera, Formats to Most Compatible, or export the photos as JPEG.",
	"toolong": "That is more than 60 pages, or more than 50 MB once made into a PDF. File it in parts.",
}

var docKinds = []string{"lease", "notice", "inspection", "other"}

type docRow struct {
	coreclient.PropertyDocument
	Added, Size string
}

type docsView struct {
	Admin bool
	Lease leaseRow
	Docs  []docRow
	Kinds []string
}

// docsRoutes serves /property/leases/{id}/documents, its post, and
// /property/leases/{id}/documents/{doc} to open one; seg starts
// "property", "leases", id, "documents".
func (h *liveHandler) docsRoutes(w http.ResponseWriter, r *http.Request, p propertyAPI, seg []string) {
	id, post := seg[2], r.Method == http.MethodPost
	switch {
	case len(seg) == 4 && !post:
		q := r.URL.Query()
		msg := docsMessages[q.Get("error")]
		if msg == "" {
			msg = propertyMessages[q.Get("error")]
		}
		h.docsPage(w, r, p, id, docsMessages[q.Get("notice")], msg)
	case len(seg) == 4:
		h.docsFile(w, r, p, id)
	case len(seg) == 5 && !post:
		h.docOpen(w, r, p, id, seg[4])
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func (h *liveHandler) docsPage(w http.ResponseWriter, r *http.Request, p propertyAPI, id, notice, errMsg string) {
	ctx := r.Context()
	_, me := h.state()
	l, err := p.GetPropertyLease(ctx, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	docs, err := p.PropertyDocuments(ctx, "lease", id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := docsView{Admin: me.Role == "admin", Lease: h.leaseRows(ctx, p, []coreclient.PropertyLease{l})[0], Kinds: docKinds}
	for _, d := range docs {
		row := docRow{PropertyDocument: d, Size: sizeWords(d.Size)}
		if t, err := time.Parse(time.RFC3339Nano, d.CreatedAt); err == nil {
			row.Added = t.In(h.loc).Format("2006-01-02")
		}
		v.Docs = append(v.Docs, row)
	}
	h.render(w, r, "property_docs", pageView{Title: "Lease documents", Me: me, Nav: "property", Notice: notice, Error: errMsg, Data: &v})
}

// docsFile reads the scan form without writing it to disk: the title, the
// kind and either page photos or one PDF.
func (h *liveHandler) docsFile(w http.ResponseWriter, r *http.Request, p propertyAPI, id string) {
	back := "/property/leases/" + url.PathEscape(id) + "/documents"
	mr, err := r.MultipartReader()
	if err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	var title, kind string
	var photos [][]byte
	var pdf []byte
	total := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			redirect(w, back+"?error=toolong")
			return
		}
		b, err := io.ReadAll(io.LimitReader(part, docsFormLimit-int64(total)+1))
		total += len(b)
		if err != nil || total > docsFormLimit {
			redirect(w, back+"?error=toolong")
			return
		}
		switch part.FormName() {
		case "title":
			title = strings.TrimSpace(string(b))
		case "kind":
			kind = string(b)
		case "pages":
			switch {
			case len(b) == 0: // an empty file input
			case bytes.HasPrefix(b, []byte("%PDF-")):
				if pdf != nil {
					redirect(w, back+"?error=mixed")
					return
				}
				pdf = b
			default:
				photos = append(photos, b)
			}
		}
	}
	switch {
	case pdf != nil && len(photos) > 0:
		redirect(w, back+"?error=mixed")
		return
	case pdf == nil && len(photos) == 0:
		redirect(w, back+"?error=nofile")
		return
	case title == "" || len(title) > 200:
		redirect(w, back+"?error=invalid")
		return
	}
	if pdf == nil {
		pdf, err = pagesToPDF(photos)
		switch {
		case errors.Is(err, errScanTooMany) || errors.Is(err, errScanTooLarge):
			redirect(w, back+"?error=toolong")
			return
		case err != nil:
			redirect(w, back+"?error=format")
			return
		}
	}
	if len(pdf) > coreclient.MaxUploadBytes {
		redirect(w, back+"?error=toolong")
		return
	}
	_, err = p.UploadPropertyDocument(r.Context(), "lease", id, title, kind, "application/pdf", pdf)
	h.propertyBack(w, r, back, err, "filed")
}

// docOpen shows a document filed over the upload path in this window, as
// its own file and never as a page.
func (h *liveHandler) docOpen(w http.ResponseWriter, r *http.Request, p propertyAPI, leaseID, docID string) {
	ctx := r.Context()
	d, err := p.GetPropertyDocument(ctx, docID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if d.OwnerType != "lease" || d.OwnerID != leaseID || d.UploadID == "" || d.Erased {
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	ct, body, err := p.OpenUpload(ctx, d.UploadID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer body.Close()
	switch ct {
	case "application/pdf", "image/jpeg", "image/png":
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", ct)
	hd.Set("Content-Disposition", "inline")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, body)
}

// sizeWords is a file size for a page, such as "2.4 MB".
func sizeWords(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	case n >= 1<<10:
		return strconv.FormatInt(n>>10, 10) + " KB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

func init() {
	livePages["property_docs"] = `{{define "content"}}{{$d := .Data}}{{$l := $d.Lease}}<div class="crumbs"><a href="/property/leases">Leases</a> · <a href="/property/leases/{{$l.ID}}">This lease</a></div>
<h1>Lease documents</h1>
<p class="hint">{{$l.Unit}} · {{$l.Residents}}</p>
<section class="panel">
  {{if $d.Docs}}<table><thead><tr><th>Title</th><th>Kind</th><th>Added</th><th>Size</th><th></th></tr></thead><tbody>
  {{range $d.Docs}}<tr><td>{{.Title}}</td><td>{{.Kind}}</td><td>{{.Added}}</td><td>{{.Size}}</td>
    <td>{{if and .UploadID (not .Erased)}}<a href="/property/leases/{{$l.ID}}/documents/{{.ID}}">Open</a>{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No documents on this lease.</p>{{end}}
</section>
{{if $d.Admin}}<section class="panel">
  <h2>Scan a signed lease</h2>
  <p class="hint">Photograph each page flat and square on with the phone, copy the photos to this computer, then choose them here in page order. They become one PDF. A PDF made elsewhere can be chosen on its own instead.</p>
  <form class="record" method="post" action="/property/leases/{{$l.ID}}/documents" enctype="multipart/form-data">
    <label class="span2">Title <input name="title" required maxlength="200" value="Signed lease"></label>
    <label>Kind <select name="kind">{{range $d.Kinds}}<option value="{{.}}">{{.}}</option>{{end}}</select></label>
    <label class="span2">Pages <input name="pages" type="file" multiple required accept="image/jpeg,image/png,application/pdf"></label>
    <div class="span2"><button type="submit">Make the PDF and file it</button></div>
  </form>
  <p class="hint">The photos' location and other camera details are not kept in the PDF. The document is erased with the lease's last resident.</p>
</section>{{end}}
{{end}}`
}
