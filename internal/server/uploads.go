package server

import (
	"net/http"

	"newmill-platform/internal/uploads/uploadhttp"
)

// The upload routes (internal/uploads, uploadhttp), behind the same sign-in
// and MFA check as every data route. They mount only when DataDeps.Files is
// set and at least one module registered a kind.
func (s *server) uploadRoutes(mux *http.ServeMux) {
	d := s.deps.Data
	if d.Files == nil {
		return
	}
	for _, k := range d.Uploads {
		if err := d.Files.Register(k); err != nil {
			panic("server: upload kind not allowed")
		}
	}
	if len(d.Uploads) == 0 {
		return
	}
	for _, rt := range uploadhttp.Routes(d.Files, "/v1/uploads") {
		mux.HandleFunc(rt.Pattern, s.withActor(actorHandler(rt.Handler)))
	}
}
