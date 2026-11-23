package reminderjob

import (
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/pgnotify"
	"newmill-platform/internal/server"
	"newmill-platform/internal/tenants/pgtenants"
)

// Job is the reminder run as a server job, for the reminders module's Jobs
// hook. It uses the server's client and scheduling services, the wording
// registered with the notifications module, settings and audit writer, and
// builds the send log, tenant switches and scheduling catalog over pool.
//
// Messages go to the local FakeSender, which sends nothing and accepts
// synthetic addresses only. A real email/SMS vendor replaces it only after
// Nicky approves one with a signed BAA (Work Order 000200, D2).
//
// If something it needs is missing, the Job has no Run, and RunJobs skips it
// and logs that.
func Job(pool *pgxpool.Pool, deps server.Deps, clients *clientsvc.Service, sched *schedsvc.Service, templates notify.Templates) server.Job {
	j := server.Job{Name: Name, Every: Every}
	if pool == nil || clients == nil || sched == nil || templates == nil ||
		deps.Settings == nil || deps.Audit == nil {
		return j
	}
	catalog, err := catalogpg.New(pool)
	if err != nil {
		return j
	}
	r, err := New(Deps{
		Schedule:  sched,
		Zones:     catalog,
		Clients:   clients,
		Tenants:   pgtenants.New(pool),
		Settings:  deps.Settings,
		SendLog:   pgnotify.New(pool),
		Sender:    notify.NewFakeSender(),
		Templates: templates,
		Audit:     deps.Audit,
		Clock:     time.Now,
	})
	if err != nil {
		return j
	}
	j.Run = r.Run
	return j
}
