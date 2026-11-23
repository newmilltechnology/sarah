package reminderjob

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/notify"
	"newmill-platform/internal/notify/pgnotify"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/server"
	"newmill-platform/internal/settings"
)

type noPolicy struct{}

func (noPolicy) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{}, nil
}

// TestJobWiresOverPool builds the job the way serverwire does, over a live
// synthetic database, and runs it once with reminders on and no appointments.
func TestJobWiresOverPool(t *testing.T) {
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	w := audit.NewWriter(audit.NewMemoryStore())
	clients, err := clientsvc.New(clientsvc.NewMemoryStore(), noPolicy{}, w)
	if err != nil {
		t.Fatal(err)
	}
	sched, err := schedsvc.New(schedsvc.NewMemoryStore(), noPolicy{}, w, clients, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(reminders.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	for k, v := range map[string]string{reminders.KeyEnabled: "true", reminders.KeySenderName: "SYNTH Clinic"} {
		if err := set.Set(ctx, tenant, k, v, "test", now); err != nil {
			t.Fatal(err)
		}
	}
	j := Job(pool, server.Deps{Audit: w, Settings: set}, clients, sched, reminderTemplates(t), notify.NewFakeSender(), pgnotify.New(pool))
	if j.Run == nil {
		t.Fatal("Job over a live pool has no Run")
	}
	if err := j.Run(ctx, tenant); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
