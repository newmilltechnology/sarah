// Package kitwire wires a record module (internal/recordkit) into a build:
// its table, its service, its staff routes under /v1/<module>, and, where
// the build has documents, the owner types of its kinds that take files,
// and the check of its Ref fields through the documents owner registry.
package kitwire

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kithttp"
	"newmill-platform/internal/recordkit/kitpg"
	"newmill-platform/internal/wire/wireutil"
)

// ServiceName is the name a record module publishes its service under:
// "records.<module>" (*recordkit.Service).
func ServiceName(mod string) string { return "records." + mod }

// OwnerType is a kind's documents owner type: "<module>.<kind>".
func OwnerType(mod, kind string) string { return mod + "." + kind }

// Module is a record module: spec's kinds over migrations, after the
// modules it requires. The spec is checked when the module is built, so a
// malformed one fails the assembly's tests, not a running server: so is a
// reference to another module's record (a customer, "<module>.<kind>")
// whose module requires does not name, so a build never carries a field
// pointing at a module it lacks.
func Module(spec recordkit.Spec, migrations fs.FS, requires ...string) module.Module {
	if err := spec.Validate(); err != nil {
		panic("kitwire: " + spec.Module + ": malformed spec")
	}
	for _, mod := range RefModules(spec) {
		if !slices.Contains(requires, mod) {
			panic("kitwire: " + spec.Module + " refers to " + mod + " without requiring it")
		}
	}
	return module.Module{Name: spec.Module, Requires: requires, Migrations: migrations,
		Data: func(c *module.Context) error {
			if c.Pool == nil || c.Deps == nil {
				return errors.New(spec.Module + " needs a database")
			}
			store, err := kitpg.New(c.Pool, spec.Module, false)
			if err != nil {
				return errors.New(spec.Module + " store")
			}
			relay := c.Deps.Relay
			set := c.Settings
			docs, haveDocs := module.Get[*documents.Service](c, documents.ServiceName)
			clients, haveClients := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			// A reference is allowed when the actor may open the record it
			// points at: a customer by the customers module's own read check
			// (its policy and the build's grants), any other record by its
			// documents owner's read check.
			refOK := func(ctx context.Context, a authz.Actor, typ, id string) error {
				if typ == custsvc.OwnerType && haveClients {
					return clients.Exists(ctx, a.TenantID, a, id)
				}
				if !haveDocs {
					return errors.New(spec.Module + ": unknown reference")
				}
				o, ok := docs.Owners().Owner(typ)
				if !ok || o.MayRead == nil {
					return errors.New(spec.Module + ": unknown reference")
				}
				return o.MayRead(ctx, a, id)
			}
			svc, err := recordkit.New(recordkit.Deps{Spec: spec, Store: store, Writer: audit.NewWriter(pgstore.New(c.Pool)),
				FieldKey: c.FieldKey, RefOK: refOK, Now: time.Now,
				Loc: func(ctx context.Context, tenantID string) (*time.Location, error) {
					if set == nil {
						return time.Local, nil
					}
					return set.Location(ctx, tenantID)
				},
				Kick: func(tenantID string) {
					if relay != nil {
						_, _ = relay.Run(context.Background(), tenantID)
					}
				}})
			if err != nil {
				return errors.New(spec.Module + " service")
			}
			if err := c.Provide(ServiceName(spec.Module), svc); err != nil {
				return errors.New(spec.Module + " service")
			}
			if haveDocs {
				for _, k := range spec.Kinds {
					if !k.Documents {
						continue
					}
					// Class P1: a record's files can name people.
					if err := docs.Owners().AddOwner(documents.Owner{Type: OwnerType(spec.Module, k.Name), Module: spec.Module,
						Class: phiguard.P1, Exists: svc.OwnerExists(k.Name), MayRead: svc.OwnerMayRead(k.Name),
						MayWrite: svc.OwnerMayWrite(k.Name)}); err != nil {
						return errors.New(spec.Module + ": documents owner")
					}
				}
			}
			wireutil.AddRoutes(c, kithttp.Routes(svc))
			return nil
		}}
}

// RefModules is the modules spec's Ref fields point into, other than its
// own: "customers" for a customer, "<module>" for "<module>.<kind>".
func RefModules(spec recordkit.Spec) []string {
	var out []string
	for _, k := range spec.Kinds {
		for _, f := range k.Fields {
			if f.Type != recordkit.Ref {
				continue
			}
			mod := "customers"
			if f.RefType != custsvc.OwnerType {
				mod, _, _ = strings.Cut(f.RefType, ".")
			}
			if mod != spec.Module && !slices.Contains(out, mod) {
				out = append(out, mod)
			}
		}
	}
	return out
}
