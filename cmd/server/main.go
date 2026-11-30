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

	"newmill-platform/internal/config"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/serverwire"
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
	if handled, err := runAsService(opts); handled {
		if err != nil {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, opts); err != nil {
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

// run serves until ctx ends.
func run(ctx context.Context, opts options) error {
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

	mods := assembly()
	// Wire fills module.Context.Server from the configuration; the
	// certificate folder is this command's flag, handed to it the same way.
	m[envCertsDir] = opts.Certs
	// The assembly decides the product: NEWMILL_BUILD is no longer read,
	// and whatever the environment says is replaced by the assembly's
	// profile, which the modules see as module.Context.Server.Build.
	profile := assemblyProfile()
	m[envBuild] = profile.Name()
	wired, err := serverwire.Wire(pool, cfg.FieldKey, logger, mods, m)
	if err != nil {
		return err
	}
	deps := wired.Deps
	deps.Build = profile
	deps.DataDir = m[envDataDir]
	// Uploads keep their sealed chunks in the data folder; without one, no
	// module takes files.
	if dir := m[envDataDir]; dir != "" {
		files, err := serverwire.Files(pool, cfg.FieldKey, filepath.Join(dir, "uploads"))
		if err != nil {
			return errors.New("uploads")
		}
		deps.Data.Files = files
	}
	deps.LockedSettings = lockedFor(assemblyFull(), m["NEWMILL_LOCKED_SETTINGS"])
	deps.Settings.Locks = deps.LockedSettings
	if bm, ok := backupManager(m); ok {
		deps.Backup = bm
		go server.NightlyBackup(ctx, deps, m[envClinicID])
	}
	// The portal listener is the portal module's own Start hook: a build
	// without the portal module links none of it. Its start-up refusals —
	// a non-local address, a half-configured TURN relay — are checked here,
	// so a misconfigured portal stops the server, as it always did.
	if err := preflightPortal(m); err != nil {
		return errors.New("portal")
	}
	// Start hooks run before the staff listener is built: the portal's adds
	// the routes that ride with its listener to deps, and a refusal stops
	// the start.
	if err := wired.Start(ctx, &deps); err != nil {
		return errors.New("module start")
	}
	server.RunJobs(ctx, deps, wired.Jobs(deps), m[envClinicID])

	srv := &http.Server{
		Addr:              opts.Addr,
		Handler:           server.New(deps),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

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
