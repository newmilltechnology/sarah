package serverwire

import (
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/tasks"
	taskmigrations "newmill-platform/internal/modules/tasks/migrations"
	"newmill-platform/internal/modules/tasks/taskshttp"
	"newmill-platform/internal/modules/tasks/taskspg"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/server"
)

// Names under which the tasks module publishes its services.
const (
	ServiceTasks      = "tasks"        // *taskssvc.Service
	ServiceTaskOwners = "tasks.owners" // *tasks.Registry: AddOwner in a Data hook
)

// TasksModule is tasks and work orders: neutral work items on any owner a
// module registers, assigned to staff or vendors. Modules that own work
// register their owner type on ServiceTaskOwners in their Data hook; the
// registry is frozen once every Data hook has run.
func TasksModule() module.Module {
	return module.Module{Name: "tasks", Migrations: taskmigrations.FS, Data: func(c *module.Context) error {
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
		addRoutes(c, taskshttp.Routes(taskshttp.Deps{Tasks: svc}))
		return nil
	}, Jobs: func(c *module.Context) []server.Job {
		if owners, ok := module.Get[*tasks.Registry](c, ServiceTaskOwners); ok {
			owners.Freeze()
		}
		return nil
	}}
}
