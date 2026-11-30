// Package module is the contract every feature module plugs into the core
// with (Nicky, 2026-11-22: "a full and a lite security core with everything
// else clipped in as a module"). A build names its modules in an assembly;
// a module not named is not wired, migrated, scheduled or shown.
//
// A Module declares what it brings: its tables, its settings, the services
// and staff routes it adds to the server, and its background jobs. Hooks
// run in the assembly's order, after the core's own dependencies exist, so a
// module may use what an earlier module it Requires has set up.
package module

import (
	"context"
	"errors"
	"io/fs"
	"regexp"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/migrate"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
)

// Context is what a module's hooks get.
type Context struct {
	Pool     *pgxpool.Pool
	FieldKey []byte
	// Deps is the server's dependencies being built: a module reads what
	// the core and earlier modules set, and adds its own (Data services,
	// Data.Modules routes, Data.Uploads kinds).
	Deps *server.Deps
	// Settings is the build's settings (every module's definitions).
	Settings *settings.Settings
	// Env reads the module configuration the server was started with: only
	// keys NEWMILL_M_<MODULE>_<NAME> (EnvKeyRE) and the exact legacy keys
	// the server named in EnvFrom's allow-list, never the core's own keys,
	// so a module cannot see the database or field keys. "" when unset.
	Env func(key string) string
	// Server is the server's own configuration a module may read: the
	// clinic id, the data folder, the certificate folder and the build
	// name, filled from the server's configuration by serverwire.Wire.
	// Read-only for modules.
	Server Server

	services map[string]any
}

// Server is the server's own configuration a module may read.
type Server struct {
	ClinicID string
	DataDir  string
	CertsDir string
	Build    string
}

// Provide publishes a service a module offers to the modules after it,
// under a name such as "customers" or "notifications". A name is given once.
func (c *Context) Provide(name string, v any) error {
	if c.services == nil {
		c.services = map[string]any{}
	}
	if name == "" || v == nil {
		return ErrAssembly
	}
	if _, dup := c.services[name]; dup {
		return ErrAssembly
	}
	c.services[name] = v
	return nil
}

// Get returns the service published under name as a T; ok is false when no
// module provided it or it is not a T.
func Get[T any](c *Context, name string) (T, bool) {
	var zero T
	if c == nil || c.services == nil {
		return zero, false
	}
	v, ok := c.services[name].(T)
	if !ok {
		return zero, false
	}
	return v, true
}

// Module is one feature, clipped into a build.
type Module struct {
	// Name is the module's id, lower case: "clientrecord", "property".
	Name string
	// Requires names the modules that must come before it in a build.
	Requires []string
	// Migrations are the module's tables, in its own version range; nil
	// for none.
	Migrations fs.FS
	// Settings are the module's setting definitions; nil for none.
	Settings func() []settings.Def
	// Data wires the module's services and staff routes; nil for none.
	Data func(c *Context) error
	// Jobs are the module's background jobs, once the server's dependencies
	// are complete; nil for none.
	Jobs func(c *Context) []server.Job
	// Start runs once, after the server is wired and before its staff
	// listener is built, for work that lasts as long as the server (a
	// queue worker, a listener of its own); it must return at once, run
	// its work in its own goroutine, and stop when ctx ends. It may add
	// staff routes to c.Deps.Data.Modules. An error stops the server's
	// start, so a misconfigured module refuses to run. nil for none.
	Start func(ctx context.Context, c *Context) error
}

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

// ErrAssembly is returned for a malformed list of modules.
var ErrAssembly = errors.New("module: bad assembly")

// Check reports whether mods is a valid build: names well formed and
// unique, every requirement earlier in the list, and every module's
// migrations merging with the core's without a clash.
func Check(core fs.FS, mods []Module) error {
	seen := map[string]bool{}
	fsys := []fs.FS{core}
	for _, m := range mods {
		if !nameRE.MatchString(m.Name) || seen[m.Name] {
			return ErrAssembly
		}
		for _, r := range m.Requires {
			if !seen[r] {
				return ErrAssembly
			}
		}
		seen[m.Name] = true
		if m.Migrations != nil {
			fsys = append(fsys, m.Migrations)
		}
	}
	if _, err := migrate.Merge(fsys...); err != nil {
		return ErrAssembly
	}
	return nil
}

// Migrations merges the core's migrations with every module's.
func Migrations(core fs.FS, mods []Module) (fs.FS, error) {
	fsys := []fs.FS{core}
	for _, m := range mods {
		if m.Migrations != nil {
			fsys = append(fsys, m.Migrations)
		}
	}
	return migrate.Merge(fsys...)
}

// Settings collects every module's setting definitions, in order.
func Settings(mods []Module) [][]settings.Def {
	var out [][]settings.Def
	for _, m := range mods {
		if m.Settings != nil {
			out = append(out, m.Settings())
		}
	}
	return out
}

// Has reports whether mods includes the module called name.
func Has(mods []Module, name string) bool {
	for _, m := range mods {
		if m.Name == name {
			return true
		}
	}
	return false
}

// EnvKeyRE is the shape of a module configuration key.
var EnvKeyRE = regexp.MustCompile(`^NEWMILL_M_[A-Z][A-Z0-9]*_[A-Z0-9_]+$`)

// EnvFrom returns an Env over the server's configuration that answers only
// module configuration keys and, as an explicit allow-list, the exact key
// names in legacy (the legacy core keys the server names for its modules,
// such as a listener's address). No other core key passes, by any name.
func EnvFrom(config map[string]string, legacy ...string) func(string) string {
	allowed := make(map[string]bool, len(legacy))
	for _, k := range legacy {
		allowed[k] = true
	}
	return func(key string) string {
		if !EnvKeyRE.MatchString(key) && !allowed[key] {
			return ""
		}
		return config[key]
	}
}
