package pgnotify

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/notify"
	notifymigrations "newmill-platform/internal/notify/migrations"
	"newmill-platform/internal/notify/reminders"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

func livePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed")
	}
	t.Cleanup(pool.Close)
	lock, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = testdb.Reset(context.WithoutCancel(ctx), pool)
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		lock.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	merged, err := migrate.Merge(coremigrations.FS, notifymigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatal(err)
	}
	return pool
}

func newTenant(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	if err := tenancy.WithTenant(context.Background(), pool, id, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, 'SYNTH-notify', '{}'::jsonb, true)`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSendLogOverPostgres(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()
	a, b := newTenant(t, pool), newTenant(t, pool)
	s := New(pool)

	ok, err := s.Claim(ctx, a, "k1")
	if err != nil || !ok {
		t.Fatalf("first claim: %v %v", ok, err)
	}
	if ok, _ := s.Claim(ctx, a, "k1"); ok {
		t.Fatal("a key in flight must not be claimed twice")
	}
	if ok, err := s.Claim(ctx, b, "k1"); err != nil || !ok {
		t.Fatalf("another clinic's same key is its own: %v %v", ok, err)
	}
	if err := s.Finish(ctx, a, "k1", notify.OutcomeSent, "fake-1"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Claim(ctx, a, "k1"); ok {
		t.Fatal("a sent key must not be claimed again")
	}
	if err := s.Finish(ctx, a, "k1", notify.OutcomeFailed, ""); err == nil {
		t.Fatal("a finished key must not be finished again")
	}
	if err := s.Finish(ctx, a, "never-claimed", notify.OutcomeSent, ""); err == nil {
		t.Fatal("an unclaimed key must not be finished")
	}

	// A failed send may be claimed again, and counts its attempts.
	if ok, _ := s.Claim(ctx, a, "k2"); !ok {
		t.Fatal("claim k2")
	}
	if err := s.Finish(ctx, a, "k2", notify.OutcomeFailed, ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Claim(ctx, a, "k2"); err != nil || !ok {
		t.Fatalf("retry after failure: %v %v", ok, err)
	}
	var attempts int
	var outcome *string
	if err := tenancy.WithTenant(ctx, pool, a, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT attempts, outcome FROM notify_send_log WHERE key = 'k2'`).Scan(&attempts, &outcome)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || outcome != nil {
		t.Fatalf("after retry: attempts %d, outcome %v", attempts, outcome)
	}

	// Row level security: clinic b sees only its own row.
	var n int
	if err := tenancy.WithTenant(ctx, pool, b, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM notify_send_log`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("clinic b sees %d rows, want 1", n)
	}

	// The app role may read, insert and update, never delete.
	var canDelete, canUpdate bool
	if err := pool.QueryRow(ctx, `SELECT has_table_privilege('newmill_app', 'notify_send_log', 'DELETE'),
		has_table_privilege('newmill_app', 'notify_send_log', 'UPDATE')`).Scan(&canDelete, &canUpdate); err != nil {
		t.Fatal(err)
	}
	if canDelete || !canUpdate {
		t.Fatalf("newmill_app: delete %v, update %v", canDelete, canUpdate)
	}
}

func TestClaimRaceOverPostgres(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()
	a := newTenant(t, pool)
	other, err := pgxpool.New(ctx, os.Getenv("NEWMILL_TEST_DB_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	logs := []*SendLog{New(pool), New(other)}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ok, err := logs[i%2].Claim(ctx, a, "race")
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d claims won, want exactly 1", wins)
	}
}

type oneAddress struct{}

func (oneAddress) Address(ctx context.Context, tenantID, clientRef string, c notify.Channel) (string, error) {
	return "synth.client@example.com", nil
}

type fullLevel struct{}

func (fullLevel) Level(ctx context.Context, tenantID string) (switches.Level, error) {
	return switches.Full, nil
}

func TestGatewayWithPostgresSendLog(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()
	a := newTenant(t, pool)
	sender := notify.NewFakeSender()
	chain := audit.NewMemoryStore()
	tmpl := notify.NewRegistry()
	if err := tmpl.Register(reminders.Templates()...); err != nil {
		t.Fatal(err)
	}
	gw, err := notify.NewGateway(sender, tmpl, oneAddress{}, fullLevel{}, New(pool), audit.NewWriter(chain))
	if err != nil {
		t.Fatal(err)
	}
	req := notify.Request{
		TenantID: a, TemplateID: reminders.TemplateID, Channel: notify.ChannelEmail,
		ClientRef: "00000000-0000-4000-8000-0000000000c1", RefType: "appointment",
		RefID: "00000000-0000-4000-8000-0000000000a1", Key: "0123456789abcdef0123456789abcdef",
		Vars: map[string]string{reminders.VarSenderName: "SYNTH Clinic", reminders.VarDate: "Tue 24 Nov", reminders.VarTime: "3:00 pm"},
	}
	if out, err := gw.Send(ctx, req); err != nil || out != notify.OutcomeSent {
		t.Fatalf("first send: %s %v", out, err)
	}
	// A second gateway over the same table, as after a restart, sends nothing.
	gw2, _ := notify.NewGateway(sender, tmpl, oneAddress{}, fullLevel{}, New(pool), audit.NewWriter(chain))
	if out, err := gw2.Send(ctx, req); err != nil || out != notify.OutcomeDuplicate {
		t.Fatalf("after restart: %s %v", out, err)
	}
	if len(sender.Sent()) != 1 {
		t.Fatalf("sent %d, want 1", len(sender.Sent()))
	}
	var outcome, pid string
	if err := tenancy.WithTenant(ctx, pool, a, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT outcome, provider_message_id FROM notify_send_log WHERE key = $1`, req.Key).Scan(&outcome, &pid)
	}); err != nil {
		t.Fatal(err)
	}
	if outcome != "sent" || pid != "fake-1" {
		t.Fatalf("row: %s %s", outcome, pid)
	}
}

func TestMigrationDownAndUp(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()
	merged, _ := migrate.Merge(coremigrations.FS, notifymigrations.FS)
	if _, err := migrate.Down(ctx, pool, merged); err != nil {
		t.Fatalf("down: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('notify_send_log') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("down must drop notify_send_log")
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
