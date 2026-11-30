// Package notifications is the notifications base module's wiring: the
// send log table, the template registry, the sender and the send log the
// sending modules build their gateways from.
package notifications

import (
	"path/filepath"
	"time"

	"newmill-platform/internal/module"
	"newmill-platform/internal/notify"
	notifymigrations "newmill-platform/internal/notify/migrations"
	"newmill-platform/internal/notify/pgnotify"
	"newmill-platform/internal/server"
	"newmill-platform/internal/wire/wireutil"
)

// Module is the notifications base module. It owns the send log table and
// publishes the template registry, the sender and the send log; a sending
// module Requires "notifications" and builds its own notify.NewGateway
// from them, with its own Contacts.
//
// The sender is published before the data folder is known, as a
// notify.DeferredSender that fails every send until the Jobs hook gives it
// the dev outbox, <data>/dev-outbox/notify: a local file that sends nothing
// anywhere and takes synthetic addresses only. A real email/SMS vendor
// replaces it only after Nicky approves one with a signed BAA (Work Order
// 000200, D2). The Jobs hook runs after every module's Data hook, so it
// also freezes the registry: no wording is added once the server runs.
func Module() module.Module {
	return module.Module{Name: "notifications", Migrations: notifymigrations.FS,
		Data: func(c *module.Context) error {
			if err := c.Provide(wireutil.ServiceNotifications, notify.NewRegistry()); err != nil {
				return err
			}
			if err := c.Provide(wireutil.ServiceNotifySender, &notify.DeferredSender{}); err != nil {
				return err
			}
			if c.Pool == nil {
				return nil // no database: no send log, so no sending module gets a Run
			}
			return c.Provide(wireutil.ServiceNotifySendLog, pgnotify.New(c.Pool))
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*notify.Registry](c, wireutil.ServiceNotifications); ok {
				reg.Freeze()
			}
			sender, ok := module.Get[*notify.DeferredSender](c, wireutil.ServiceNotifySender)
			if ok && c.Deps != nil && c.Deps.DataDir != "" && !sender.Ready() {
				if dev, err := notify.NewDevSender(filepath.Join(c.Deps.DataDir, "dev-outbox", "notify"), time.Now); err == nil {
					_ = sender.Set(dev)
				}
			}
			return nil
		}}
}
