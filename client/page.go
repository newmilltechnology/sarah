package main

import (
	"bytes"
	"html/template"
	"net/http"

	"newmill-platform/assets"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const securityPolicy = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'"

const pageTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>New Mill - preview (synthetic data)</title>
<style>
:root {
  --nm-black: #141414;
  --nm-brass: #B38B3A;
  --nm-cream: #F2EEE6;
}
html, body {
  margin: 0;
  padding: 0;
  background: var(--nm-cream);
  color: var(--nm-black);
  font-family: system-ui, sans-serif;
}
header {
  display: flex;
  align-items: center;
  gap: 1rem;
  padding: 1rem 1.5rem;
  background: var(--nm-black);
  color: var(--nm-cream);
  border-bottom: 3px solid var(--nm-brass);
}
header img {
  width: 180px;
  height: auto;
}
.banner-text {
  font-weight: 600;
  letter-spacing: 0.02em;
}
main {
  padding: 1.5rem;
}
table {
  width: 100%;
  border-collapse: collapse;
}
th, td {
  text-align: left;
  padding: 0.6rem 0.75rem;
  border-bottom: 1px solid var(--nm-brass);
}
th {
  background: var(--nm-black);
  color: var(--nm-cream);
}
td {
  color: var(--nm-black);
}
</style>
</head>
<body>
<header>
  <img src="/brand/lockup.svg" alt="New Mill">
  <span class="banner-text">{{.HeaderLine}}</span>
</header>
<main>
  <table>
    <thead>
      <tr><th>Name</th><th>Status</th><th>Phone</th><th>Email</th></tr>
    </thead>
    <tbody>
    {{range .Records}}
      <tr>
        <td>{{.PreferredName}} {{.LegalName}}</td>
        <td>{{.Status}}</td>
        <td>{{.Phone}}</td>
        <td>{{.Email}}</td>
      </tr>
    {{end}}
    </tbody>
  </table>
</main>
</body>
</html>
`

type pageData struct {
	HeaderLine string
	Records    []clientfixtures.Record
}

type pageHandler struct {
	recs []clientfixtures.Record
	tmpl *template.Template
}

func newHandler(recs []clientfixtures.Record) http.Handler {
	return &pageHandler{
		recs: recs,
		tmpl: template.Must(template.New("page").Parse(pageTemplate)),
	}
}

func (h *pageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", securityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte("method not allowed\n"))
		return
	}

	switch r.URL.Path {
	case "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var buf bytes.Buffer
		if err := h.tmpl.Execute(&buf, pageData{
			HeaderLine: clientfixtures.HeaderLine,
			Records:    h.recs,
		}); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(buf.Bytes())
		}
	case "/brand/lockup.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(assets.LockupColorSVG)
		}
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found\n"))
	}
}
