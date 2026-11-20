package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/config"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/keys/pgkeys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/serverwire"
	"newmill-platform/internal/tenants/pgtenants"
)

// The security-key relying party (queue task 674). The Wails window's page
// origin is http://wails.localhost in development; the packaged build's
// origin must be checked before release.
const (
	keyRPID   = "wails.localhost"
	keyOrigin = "http://wails.localhost"
)

type options struct {
	Env   string
	Addr  string
	Certs string
}

func main() {
	opts, err := parseOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed: parse flags")
		os.Exit(1)
	}
	if err := validateAddr(opts.Addr); err != nil {
		fmt.Fprintln(os.Stderr, "failed: "+err.Error())
		os.Exit(1)
	}
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "failed: "+err.Error())
		os.Exit(1)
	}
}

func parseOptions(args []string) (options, error) {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	env := fs.String("env", ".env", "env file")
	addr := fs.String("addr", "127.0.0.1:8443", "listen address")
	certs := fs.String("certs", "dev/certs", "certificate directory")
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	return options{Env: *env, Addr: *addr, Certs: *certs}, nil
}

func validateAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("addr must be host:port")
	}
	if host != "127.0.0.1" {
		return errors.New("addr host must be 127.0.0.1")
	}
	return nil
}

func run(opts options) error {
	m, err := config.Load(opts.Env)
	if err != nil {
		return errors.New("load config")
	}
	if err := config.Require(m, config.EnvDBDSN, config.EnvFieldKey); err != nil {
		return errors.New("config missing required keys")
	}
	cfg, err := config.FromMap(m)
	if err != nil {
		return errors.New("invalid field key")
	}

	pool, err := pgxpool.New(context.Background(), cfg.DBDSN)
	if err != nil {
		return errors.New("open database pool")
	}
	defer pool.Close()

	logger := slog.New(phiguard.NewAllowHandler(
		slog.NewJSONHandler(os.Stderr, nil),
		"action", "outcome", "code",
	))

	rp, err := keys.NewRelyingParty(keyRPID, []string{keyOrigin})
	if err != nil {
		return errors.New("security key relying party")
	}

	data, relay, err := serverwire.DataDeps(pool, cfg.FieldKey)
	if err != nil {
		return err
	}

	deps := server.Deps{
		Users:    pgusers.New(pool),
		Sessions: session.NewManager(pgsession.New(pool), time.Now),
		Audit:    audit.NewWriter(pgstore.New(pool)),
		Tenants:  pgtenants.New(pool),
		FieldKey: cfg.FieldKey,
		Clock:    time.Now,
		Log:      logger,

		Keys:         pgkeys.New(pool),
		RelyingParty: rp,
		Data:         data,
		Relay:        relay,
	}

	srv := &http.Server{
		Addr:              opts.Addr,
		Handler:           server.New(deps),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	fmt.Printf("listening on %s\n", opts.Addr)
	err = srv.ListenAndServeTLS(
		filepath.Join(opts.Certs, "cert.pem"),
		filepath.Join(opts.Certs, "key.pem"),
	)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("serve")
	}
	return nil
}
