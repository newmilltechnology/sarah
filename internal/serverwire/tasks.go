package serverwire

import (
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/modules/tasks"
	taskmigrations "newmill-platform/internal/modules/tasks/migrations"
	"newmill-platform/internal/modules/tasks/taskshttp"
	"newmill-platform/internal/modules/tasks/taskspg"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
)

// Names under which the tasks module publishes its services.
const (
	ServiceTasks      = "tasks"        // *taskssvc.Service
	ServiceTaskOwners = "tasks.owners" // *tasks.Registry: AddOwner in a Data hook

	// DocumentOwnerItem is the documents owner type for files on a work item.
	DocumentOwnerItem = "tasks.item"
)

// TasksModule is tasks and work orders: neutral work items on any owner a
// module registers, assigned to staff or vendors. Modules that own work
// register their owner type on ServiceTaskOwners in their Data hook; the
// registry is frozen once every Data hook has run.
func TasksModule() module.Module {
	return module.Module{Name: "tasks", Requires: []string{"documents"}, Migrations: taskmigrations.FS, Data: func(c *module.Context) error {
		store, err := taskspg.New(c.Pool)
		if err != nil {
			return errors.New("tasks store")
		}
		owners := tasks.NewRegistry()
		svc, err := taskssvc.New(store, pgpolicy.New(c.Pool), audit.NewWriter(pgstore.New(c.Pool)), owners, time.Now)
		if err != nil {
			return errors.New("tasks service")
		}
		for name, v := range map[string]any{ServiceTasks: svc, ServiceTaskOwners: owners} {
			if err := c.Provide(name, v); err != nil {
				return errors.New("tasks services")
			}
		}
		docs, ok := module.Get[*documents.Service](c, "documents")
		if !ok {
			return errors.New("tasks: documents service")
		}
		// Files on a work item: the item's own rules decide, and documents
		// audits the file access. Class P1: work notes can name people.
		if err := docs.Owners().AddOwner(documents.Owner{Type: DocumentOwnerItem, Module: "tasks", Class: phiguard.P1,
			Exists: svc.ItemExists, MayRead: svc.MayReadItem, MayWrite: svc.MayWriteItem}); err != nil {
			return errors.New("tasks: documents owner")
		}
		addRoutes(c, taskshttp.Routes(taskshttp.Deps{Tasks: svc}))
		return nil
	}, Jobs: func(c *module.Context) []server.Job {
		if owners, ok := module.Get[*tasks.Registry](c, ServiceTaskOwners); ok {
			owners.Freeze()
		}
		return nil
	}}
}
