package notifications

import (
	"testing"

	"newmill-platform/internal/module"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/wire/wireutil"
)

// Without a database the module publishes the registry and the deferred
// sender and makes no send log, so no sending module gets a Run.
func TestModuleWithoutDatabase(t *testing.T) {
	m := Module()
	if m.Name != "notifications" || m.Migrations == nil || m.Data == nil || m.Jobs == nil {
		t.Fatalf("notifications module %+v", m)
	}
	c := &module.Context{Deps: &server.Deps{}}
	if err := m.Data(c); err != nil {
		t.Fatalf("Data: %v", err)
	}
	if _, ok := module.Get[*notify.Registry](c, wireutil.ServiceNotifications); !ok {
		t.Fatal("no registry")
	}
	if _, ok := module.Get[*notify.DeferredSender](c, wireutil.ServiceNotifySender); !ok {
		t.Fatal("no sender")
	}
	if _, ok := module.Get[notify.SendLog](c, wireutil.ServiceNotifySendLog); ok {
		t.Fatal("a send log without a database")
	}
	// A module registers its wording; Jobs freezes the registry, so
	// nothing is added once the server runs. With no data folder the
	// deferred sender stays unready and sends nothing.
	reg, _ := module.Get[*notify.Registry](c, wireutil.ServiceNotifications)
	tpl := notify.Template{ID: "notifications.test",
		Vars: []notify.Var{{Name: "sender_name", Class: phiguard.P0}},
		Texts: []notify.Text{
			{Channel: notify.ChannelEmail, Level: switches.Full, Subject: "SYNTH Reminder", Body: "SYNTH: {{sender_name}}."},
			{Channel: notify.ChannelSMS, Level: switches.Full, Body: "SYNTH: {{sender_name}}."},
		}}
	if err := reg.Register(tpl); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if jobs := m.Jobs(c); len(jobs) != 0 {
		t.Fatalf("jobs %+v", jobs)
	}
	tpl2 := tpl
	tpl2.ID = "notifications.later"
	if err := reg.Register(tpl2); err == nil {
		t.Fatal("the registry was not frozen")
	}
}
