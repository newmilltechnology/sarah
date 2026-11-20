package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
	"newmill-platform/internal/testdb"
)

func chicago(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no time zone data")
	}
	return loc
}

func TestPlanWeekIsFiveWeekdaysOfSix(t *testing.T) {
	loc := chicago(t)
	friday := time.Date(2026, 11, 20, 20, 0, 0, 0, loc)
	plan := planWeek(friday, loc)
	if len(plan) != 30 {
		t.Fatalf("planned %d appointments; want 30", len(plan))
	}
	days := map[string]bool{}
	for _, p := range plan {
		local := p.start.In(loc)
		if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
			t.Fatalf("an appointment on a weekend: %v", local)
		}
		if !local.After(friday) || p.end.Sub(p.start) != 50*time.Minute || p.start.Location() != time.UTC {
			t.Fatalf("bad appointment %v to %v", p.start, p.end)
		}
		if p.client < 0 || p.client >= teamCount {
			t.Fatalf("client index %d", p.client)
		}
		days[local.Format("2006-01-02")] = true
	}
	if len(days) != 5 || !days["2026-11-23"] {
		t.Fatalf("days = %v; want the five weekdays from Monday 23rd", days)
	}
}

func TestCredentialsTextAndRefusals(t *testing.T) {
	s, err := newStaff(authz.RoleClinician, "SYNTH Clinician", "synth.clinician.x@example.test")
	if err != nil {
		t.Fatal(err)
	}
	text := credentialsText("SYNTH-clinic", []staff{s})
	for _, want := range []string{"SYNTHETIC", "clinic: SYNTH-clinic", "clinician", s.email, s.password, "otpauth://totp/Bedstone:"} {
		if !strings.Contains(text, want) {
			t.Errorf("credentials text lacks %q", want)
		}
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "creds.txt")
	if err := os.WriteFile(out, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var printed bytes.Buffer
	if err := run(context.Background(), filepath.Join(dir, "missing.env"), out, chicago(t), time.Now(), &printed); err == nil ||
		!strings.Contains(printed.String(), "refused") {
		t.Fatalf("run over an existing file = %v, %q", err, printed.String())
	}
	printed.Reset()
	if err := run(context.Background(), filepath.Join(dir, "missing.env"), filepath.Join(dir, "new.txt"), chicago(t), time.Now(), &printed); err == nil ||
		printed.String() != "failed: load env file\n" {
		t.Fatalf("run without an env file = %v, %q", err, printed.String())
	}
	if c := synthClient(fixtureRecord()); !strings.HasPrefix(c.LegalName, "SYNTH") || !c.Synthetic {
		t.Errorf("synthClient = %q, %v", c.LegalName, c.Synthetic)
	}
}

func TestSeedClinicOverPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	all, _ := allmigrations.FS()
	if err := migrate.Up(ctx, pool, all); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	key := make([]byte, 32)
	clinicID, people, err := seedClinic(ctx, pool, key, chicago(t), time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seedClinic: %v", err)
	}
	if len(people) != 3 {
		t.Fatalf("staff = %d", len(people))
	}
	events, err := pgstore.New(pool).All(ctx, clinicID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	tally := map[string]int{}
	for _, e := range events {
		tally[e.Action+"/"+e.Outcome]++
	}
	if tally["care_team.add/allowed"] != teamCount || tally["scheduling.appointment.book/allowed"] != 30 ||
		tally["client_note.write/allowed"] != 3 {
		t.Fatalf("chain tally = %v", tally)
	}
}

func fixtureRecord() clientfixtures.Record {
	return clientfixtures.Generate(1, 1, "SYNTH-tenant")[0]
}
