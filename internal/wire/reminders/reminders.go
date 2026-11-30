// Package reminders is the appointment reminders module's wiring.
package reminders

import (
	"errors"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/reminderjob"
	remindersm "newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// Module is appointment reminders through the notify gateway. It
// registers its wording with the notifications module.
func Module() module.Module {
	return module.Module{Name: "reminders", Requires: []string{"customers", "scheduling", "notifications"},
		Settings: remindersm.Settings,
		Data: func(c *module.Context) error {
			reg, ok := module.Get[*notify.Registry](c, wireutil.ServiceNotifications)
			if !ok {
				return errors.New("reminders: no notifications registry")
			}
			return reg.Register(remindersm.Templates()...)
		},
		Jobs: func(c *module.Context) []server.Job {
			clients, _ := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
			sched, _ := module.Get[*schedsvc.Service](c, schedapi.ServiceAppointments)
			// Interfaces stay nil when a service is missing (never a typed
			// nil), so the job is built without a Run.
			var templates notify.Templates
			if reg, ok := module.Get[*notify.Registry](c, wireutil.ServiceNotifications); ok && reg != nil {
				templates = reg
			}
			sender, _ := module.Get[notify.Sender](c, wireutil.ServiceNotifySender)
			sendLog, _ := module.Get[notify.SendLog](c, wireutil.ServiceNotifySendLog)
			return []server.Job{reminderjob.Job(c.Pool, *c.Deps, clients, sched, templates, sender, sendLog)}
		}}
}
