package server

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// The data routes: the core's staff list, then every module's routes behind
// the same sign-in and MFA check. The client record, its notes and care team
// and the schedule are modules too since plan v2 step 2 (2026-11-22): a build
// without them has none of their routes.

// DataDeps are what the data routes serve.
type DataDeps struct {
	// Modules are routes a module mounts behind the sign-in and MFA check;
	// each handler gets the caller as an authz.Actor and decides and audits
	// for itself.
	Modules []ModuleRoute
	// Files runs the upload path (internal/uploads); nil, or no Uploads,
	// mounts no upload route.
	Files *uploads.Service
	// Uploads are the kinds of file modules take through Files.
	Uploads []uploads.Kind
}

// ModuleRoute is one route a module mounts: a net/http pattern under
// /v1/<segment>, its handler, and its body limit (zero: moduleBodyBytes).
type ModuleRoute struct {
	Pattern string
	Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)
	MaxBody int64
}

func (s *server) dataRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/staff", s.withActor(s.handleStaff))
	for _, m := range s.deps.Data.Modules {
		if err := checkModulePattern(m.Pattern); err != nil || m.Handler == nil || m.MaxBody < 0 || m.MaxBody > maxModuleBodyBytes {
			panic("server: module route pattern not allowed")
		}
		h, limit := m.Handler, m.MaxBody
		if limit == 0 {
			limit = moduleBodyBytes
		}
		mux.HandleFunc(m.Pattern, s.withActor(func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			h(w, r, a)
		}))
	}
}

// moduleBodyBytes is the default body limit of a module route, and
// maxModuleBodyBytes the most a route may ask for (files have the upload
// path).
const (
	moduleBodyBytes    = 64 << 10
	maxModuleBodyBytes = 1 << 20
)

// coreSegments are the first path segments under /v1/ the core serves; no
// module may mount a route there.
var coreSegments = map[string]bool{
	"login": true, "mfa": true, "logout": true, "me": true, "admin": true,
	"keys": true, "staff": true, "enroll": true, "uploads": true,
}

var (
	patternMethodRE  = regexp.MustCompile(`^[A-Z]+$`)
	moduleSegmentRE  = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	errModulePattern = errors.New("server: module route pattern not allowed")
)

// checkModulePattern accepts "[METHOD ]/v1/<segment>[/...]" where
// <segment> is a lower-case segment the core does not serve.
func checkModulePattern(p string) error {
	path := p
	if method, rest, ok := strings.Cut(p, " "); ok {
		if !patternMethodRE.MatchString(method) {
			return errModulePattern
		}
		path = rest
	}
	rest, ok := strings.CutPrefix(path, "/v1/")
	if !ok {
		return errModulePattern
	}
	seg, _, _ := strings.Cut(rest, "/")
	if !moduleSegmentRE.MatchString(seg) || coreSegments[seg] {
		return errModulePattern
	}
	return nil
}

// actorHandler is a handler that runs with the caller's actor.
type actorHandler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// withActor resolves a verified, enabled caller to an authz.Actor.
func (s *server) withActor(h actorHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, u, ok := s.verifiedSession(w, r)
		if !ok {
			return
		}
		h(w, r, authz.Actor{TenantID: sess.TenantID, UserID: u.ID, Role: u.Role, MFAVerified: true})
	}
}

// writeServiceError turns a service's error into a status and a code. The
// error's text never reaches the client.
func writeServiceError(w http.ResponseWriter, err error) {
	code := phiguard.ClientOf(err).Code
	status := http.StatusInternalServerError
	switch code {
	case phiguard.ErrNotFound:
		status = http.StatusNotFound
	case phiguard.ErrForbidden:
		status = http.StatusForbidden
	case phiguard.ErrInvalid:
		status = http.StatusBadRequest
	case phiguard.ErrUnauthenticated:
		status = http.StatusUnauthorized
	}
	writeError(w, status, code)
}

// pathID returns the {id} path value when it is a canonical uuid.
func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return "", false
	}
	return id, true
}

// --- staff.

type staffItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// handleStaff lists the clinic's enabled staff: ids, names and roles only,
// so the schedule can name staff and an admin can pick one.
func (s *server) handleStaff(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	lister, ok := s.deps.Users.(users.Lister)
	if !ok {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	}
	list, err := lister.ListByTenant(r.Context(), a.TenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]staffItem, 0, len(list))
	for _, u := range list {
		if u.DisabledAt != nil {
			continue
		}
		out = append(out, staffItem{ID: u.ID, DisplayName: u.DisplayName, Role: string(u.Role)})
	}
	writeJSON(w, http.StatusOK, out)
}
