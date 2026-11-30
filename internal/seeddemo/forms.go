package seeddemo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/settings/pgsettings"
	documentswire "newmill-platform/internal/wire/documents"
	formswire "newmill-platform/internal/wire/forms"
	"newmill-platform/internal/wire/wireutil"
)

// template is one form template a seed publishes.
type template struct {
	name string
	def  forms.Definition
}

// publishTemplates puts each template in admin's business as a published
// forms template, through the forms module's own wiring, so it is audited
// as staff making it would be. mods is the build's modules, whose settings
// the forms service reads. Every build carries documents and forms.
func publishTemplates(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, relay *audit.Relay, admin authz.Actor, mods []module.Module, ts []template) error {
	registry := settings.NewRegistry()
	if err := registry.Register(settings.CoreDefs()...); err != nil {
		return errors.New("core settings")
	}
	for _, defs := range module.Settings(mods) {
		if err := registry.Register(defs...); err != nil {
			return errors.New("module settings")
		}
	}
	deps := server.Deps{Relay: relay}
	c := &module.Context{Pool: pool, FieldKey: fieldKey, Deps: &deps,
		Settings: &settings.Settings{Registry: registry, Store: pgsettings.New(pool)}}
	for _, m := range []module.Module{documentswire.Module(), formswire.Module()} {
		if err := m.Data(c); err != nil {
			return errors.New("forms services")
		}
	}
	svc, ok := module.Get[*formsvc.Service](c, wireutil.ServiceForms)
	if !ok {
		return errors.New("no forms service")
	}
	for _, tp := range ts {
		t, err := svc.CreateTemplate(ctx, admin, tp.name)
		if err != nil {
			return errors.New("create")
		}
		if _, err := svc.SaveDraft(ctx, admin, t.ID, tp.def); err != nil {
			return errors.New("draft")
		}
		if _, err := svc.Publish(ctx, admin, t.ID); err != nil {
			return errors.New("publish")
		}
	}
	return nil
}
