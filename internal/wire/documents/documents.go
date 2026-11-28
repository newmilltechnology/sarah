package documents

import (
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/module"
	documentsm "newmill-platform/internal/modules/documents"
	"newmill-platform/internal/modules/documents/dochttp"
	"newmill-platform/internal/modules/documents/docpg"
	docmigrations "newmill-platform/internal/modules/documents/migrations"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// Module is documents: files filed under any record of any module that
// registers an owner type, a neutral base module. It publishes one
// service, *documents.Service, as documents.ServiceName ("documents"); a
// module adds its owner types through Service.Owners().AddOwner in its
// own Data hook, after this module in the assembly. Its file kind joins
// the core's upload path. The upload path is built after the Data hooks,
// once the data folder is known, so the Jobs hook hands it to the
// service; until then, and in a build with no data folder, Start and Put
// refuse. The Jobs hook also freezes the owner registry.
func Module() module.Module {
	return module.Module{Name: documentsm.Name, Migrations: docmigrations.FS, Settings: documentsm.Settings,
		Data: func(c *module.Context) error {
			store, err := docpg.New(c.Pool)
			if err != nil {
				return errors.New("documents store")
			}
			var set documentsm.SettingsReader
			if c.Settings != nil {
				set = c.Settings
			}
			svc, err := documentsm.New(documentsm.Deps{Store: store, Writer: audit.NewWriter(pgstore.New(c.Pool)),
				Owners: documentsm.NewRegistry(), Settings: set, Files: c.Deps.Data.Files, Clock: time.Now})
			if err != nil {
				return errors.New("documents service")
			}
			if err := c.Provide(documentsm.ServiceName, svc); err != nil {
				return errors.New("documents service name")
			}
			wireutil.AddRoutes(c, dochttp.Routes(svc))
			c.Deps.Data.Uploads = append(c.Deps.Data.Uploads, svc.UploadKindDef())
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if svc, ok := module.Get[*documentsm.Service](c, documentsm.ServiceName); ok {
				if c.Deps != nil {
					svc.SetFiles(c.Deps.Data.Files)
				}
				svc.Owners().Freeze()
			}
			return nil
		}}
}
