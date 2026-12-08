// Package serverwire builds the server's data services over PostgreSQL,
// for cmd/server and the acceptance tests alike. It carries the core
// only: each module's wiring lives in its own package under
// internal/wire, and an assembly under internal/assembly names them.
// serverwire imports no module package, so a server binary built with an
// assembly that names no modules links no module code at all.
package serverwire

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/identity/keys"
	"newmill-platform/internal/identity/keys/pgkeys"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	"newmill-platform/internal/tenants/pgtenants"
	"newmill-platform/internal/uploads"
	"newmill-platform/internal/uploads/pguploads"
	"newmill-platform/internal/wire/wireutil"
	coremigrations "newmill-platform/server/migrations"
)

// The configuration keys Wire reads into module.Context.Server. cmd/server
// adds NEWMILL_CERTS_DIR (from its -certs flag) to the configuration it
// passes to Wire.
const (
	envClinicID  = "NEWMILL_CLINIC_ID"
	envDataDir   = "NEWMILL_DATA_DIR"
	envCertsDir  = "NEWMILL_CERTS_DIR"
	envBuildName = "NEWMILL_BUILD"
)

// The security-key relying party. The Wails window's page origin is
// http://wails.localhost; the packaged build's origin was checked for the
// installer (packaging/windows) and is the same.
const (
	KeyRPID   = "wails.localhost"
	KeyOrigin = "http://wails.localhost"
)

// Wired is a build's server dependencies, and the module context its
// modules' jobs read the services the modules published.
type Wired struct {
	Deps server.Deps
	ctx  *module.Context
	mods []module.Module
}

// DepsFor builds the core's dependencies and runs each module's Data hook;
// see Wire.
func DepsFor(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger, mods []module.Module) (server.Deps, error) {
	w, err := Wire(pool, fieldKey, logger, mods, nil)
	if err != nil {
		return server.Deps{}, err
	}
	return w.Deps, nil
}

// Wire builds the core's dependencies over pool, then runs each module's
// Data hook in order. A module not in mods is not wired.
// config is the server's configuration; modules see only their own keys
// (module.EnvFrom) and the legacy keys wireutil.LegacyEnvKeys names, and
// its Server section (clinic id, data folder, certificate folder, build)
// is read from it. nil config gives them none.
func Wire(pool *pgxpool.Pool, fieldKey []byte, logger *slog.Logger, mods []module.Module, config map[string]string) (*Wired, error) {
	if err := module.Check(coremigrations.FS, mods); err != nil {
		return nil, errors.New("module assembly")
	}
	registry := settings.NewRegistry()
	if err := registry.Register(settings.CoreDefs()...); err != nil {
		return nil, errors.New("core settings")
	}
	for _, defs := range module.Settings(mods) {
		if err := registry.Register(defs...); err != nil {
			return nil, errors.New("module settings")
		}
	}
	rp, err := keys.NewRelyingParty(KeyRPID, []string{KeyOrigin})
	if err != nil {
		return nil, errors.New("security key relying party")
	}
	set := &settings.Settings{Registry: registry, Store: pgsettings.New(pool)}
	deps := server.Deps{
		Users:        pgusers.New(pool),
		Sessions:     session.NewManager(pgsession.New(pool), time.Now),
		Audit:        audit.NewWriter(pgstore.New(pool)),
		Tenants:      pgtenants.New(pool),
		FieldKey:     fieldKey,
		Clock:        time.Now,
		Log:          logger,
		Keys:         pgkeys.New(pool),
		RelyingParty: rp,
		Relay:        audit.NewRelay(pgstore.New(pool)),
		Settings:     set,
	}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps, Settings: set,
		Env:    module.EnvFrom(config, wireutil.LegacyEnvKeys...),
		Server: module.Server{ClinicID: config[envClinicID], DataDir: config[envDataDir], CertsDir: config[envCertsDir], Build: config[envBuildName]}}
	for _, m := range mods {
		if m.Data == nil {
			continue
		}
		if err := m.Data(c); err != nil {
			return nil, err
		}
	}
	// The customers registry, in a build that carries the customers
	// module, gives /v1/me its words; the server function names no type
	// of its own, so the core keeps no module import.
	if words, ok := customerWordFunc(c); ok {
		deps.CustomerWords = words
	}
	if write, ok := customerWriteFunc(c); ok {
		deps.CustomerWrite = write
	}
	return &Wired{Deps: deps, ctx: c, mods: mods}, nil
}

// Service returns the service a module published in the build's module
// context under name, and reports whether it is there. A caller that
// needs one reaches it by shape, as customerweb.Directory does, and the
// core never imports the module that published it.
func (w *Wired) Service(name string) (any, bool) {
	if w == nil || w.ctx == nil {
		return nil, false
	}
	return module.Get[any](w.ctx, name)
}

// Jobs is the core's own jobs and every module's, over final, the server's
// dependencies as cmd/server completed them.
func (w *Wired) Jobs(final server.Deps) []server.Job {
	w.ctx.Deps = &final
	var jobs []server.Job
	for _, m := range w.mods {
		if m.Jobs != nil {
			jobs = append(jobs, m.Jobs(w.ctx)...)
		}
	}
	if final.Data.Files != nil {
		jobs = append(jobs, uploadSweep(final.Data.Files))
	}
	return jobs
}

// Start runs every module's Start hook with the server's context, once the
// dependencies are final and before the staff listener is built: a hook
// may add staff routes to final.Data.Modules, which cmd/server then
// serves. The first hook that fails stops the start; the error names
// the module only.
func (w *Wired) Start(ctx context.Context, final *server.Deps) error {
	if final == nil {
		return errors.New("module start needs the server's dependencies")
	}
	w.ctx.Deps = final
	for _, m := range w.mods {
		if m.Start == nil {
			continue
		}
		if err := m.Start(ctx, w.ctx); err != nil {
			return errors.New(m.Name)
		}
	}
	return nil
}

// Files builds the upload path over pool, keeping sealed chunks under dir.
// Modules add their kinds to server.DataDeps.Uploads.
func Files(pool *pgxpool.Pool, fieldKey []byte, dir string) (*uploads.Service, error) {
	blobs, err := uploads.NewBlobs(dir, fieldKey)
	if err != nil {
		return nil, errors.New("upload folder")
	}
	svc, err := uploads.New(pguploads.New(pool), blobs, audit.NewWriter(pgstore.New(pool)), time.Now)
	if err != nil {
		return nil, errors.New("uploads")
	}
	return svc, nil
}

// uploadSweep abandons unfinished uploads once they are a day old.
func uploadSweep(files *uploads.Service) server.Job {
	return server.Job{Name: "uploads.sweep", Every: time.Hour, Run: func(ctx context.Context, tenantID string) error {
		_, err := files.Sweep(ctx, tenantID)
		return err
	}}
}
