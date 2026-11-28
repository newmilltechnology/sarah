package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/build"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/server"
	"newmill-platform/internal/serverwire"
)

// envPortalAddr turns on the client portal: its own listener, apart from the
// staff API, so only it would face the internet once a host is chosen. Unset,
// the public pages are off; the portal's staff routes are mounted anyway (by
// its module's Data hook) and making a link answers 503 portal_off. Until a
// host is chosen it must be a 127.0.0.1 address, as the staff listener's is.
const envPortalAddr = "NEWMILL_PORTAL_ADDR"

// portalListener builds the portal's listener when env turns it on: it
// freezes the link purposes, turns link making on, adds the routes that ride
// with the listener (telehealth's) to deps and returns the server for its
// own listener, or nil when the portal is off. wired is the build's module
// wiring, which built the portal in the portal module's Data hook.
func portalListener(ctx context.Context, env map[string]string, pool *pgxpool.Pool, wired *serverwire.Wired, deps *server.Deps, fieldKey []byte) (*http.Server, error) {
	addr := env[envPortalAddr]
	if addr == "" {
		return nil, nil
	}
	if err := validateAddr(addr); err != nil {
		return nil, errors.New("portal addr host must be 127.0.0.1")
	}
	relay, err := startTurn(ctx, env)
	if err != nil {
		return nil, err
	}
	// Field workers sign in on the portal only in a property build. The
	// customers' sign-in is the core's: every build whose assembly carries
	// the customers module and whose customers module publishes a
	// directory gets it; a build without one gets no customer portal.
	var field *fieldweb.Field
	var customer *customerweb.Portal
	if deps.Build == build.Property {
		field, err = serverwire.Field(pool, fieldKey, deps.Data.Files, env[envClinicID])
		if err != nil {
			return nil, err
		}
	}
	customer, err = serverwire.Customer(pool, fieldKey, env[envClinicID], env[envDataDir], wired)
	if err != nil {
		return nil, err
	}
	if deps.Build == build.Property && customer != nil {
		if err := serverwire.PropertyAccountPages(pool, fieldKey, customer); err != nil {
			return nil, err
		}
	}
	routes, public, err := wired.Portal(pool, deps, "https://"+addr, relay, field, customer)
	if err != nil {
		return nil, err
	}
	deps.Data.Modules = append(deps.Data.Modules, routes...)
	return &http.Server{
		Addr:              addr,
		Handler:           public,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}, nil
}

// servePortal serves the portal listener until ctx ends. A failure stops
// the portal only; the staff listener goes on.
func servePortal(ctx context.Context, srv *http.Server, certs string) {
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	_ = srv.ListenAndServeTLS(filepath.Join(certs, "cert.pem"), filepath.Join(certs, "key.pem"))
}
