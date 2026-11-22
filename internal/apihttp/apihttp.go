// Package apihttp is the small shared plumbing of the staff API's handlers,
// for the core and for modules alike: JSON in and out, errors as a code only
// (phiguard), and path ids. It imports no module and not the server, so a
// module's HTTP package can use it and the server can mount the result.
package apihttp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
)

// Handler is a staff API handler, given the signed-in caller.
type Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// Route is a pattern and its handler. MaxBody is the request body limit;
// zero means the server's default for module routes.
type Route struct {
	Pattern string
	Handler Handler
	MaxBody int64
}

// DefaultBodyBytes is the body limit of a JSON request.
const DefaultBodyBytes = 4096

// WriteJSON writes v as JSON with status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes {"error": code} with status.
func WriteError(w http.ResponseWriter, status int, code phiguard.Code) {
	WriteJSON(w, status, map[string]string{"error": string(code)})
}

// WriteNoContent answers 204.
func WriteNoContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// StatusOf is the HTTP status of a client error code.
func StatusOf(code phiguard.Code) int {
	switch code {
	case phiguard.ErrNotFound:
		return http.StatusNotFound
	case phiguard.ErrForbidden:
		return http.StatusForbidden
	case phiguard.ErrInvalid:
		return http.StatusBadRequest
	case phiguard.ErrUnauthenticated:
		return http.StatusUnauthorized
	}
	return http.StatusInternalServerError
}

// WriteServiceError writes a service's error as its code; the error's text
// never reaches the client.
func WriteServiceError(w http.ResponseWriter, err error) {
	code := phiguard.ClientOf(err).Code
	WriteError(w, StatusOf(code), code)
}

// DecodeJSON reads one JSON object of at most limit bytes into dst: the
// request must say application/json, and unknown fields or trailing data
// are refused.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if strings.TrimSpace(r.Header.Get("Content-Type")) != "application/json" {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return false
	}
	return true
}

// PathID returns the {id} path value when it is a canonical uuid, and
// answers 404 otherwise.
func PathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		WriteError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return "", false
	}
	return id, true
}

// IDResponse is the answer to a create: the new id.
type IDResponse struct {
	ID string `json:"id"`
}
