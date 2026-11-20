package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	coremigrations "newmill-platform/server/migrations"
)

// This module owns versions 7001-7999.
const (
	minVersion = int64(7001)
	maxVersion = int64(7999)
)

var (
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+.+?\bTO\s+[^;]+;`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
)

// allowedLiterals are the only quoted literals these files may hold: the
// status and role values and the tenant policy's setting key. Anything else
// in quotes could only be data, and these files carry none.
var allowedLiterals = map[string]bool{
	"scheduled": true, "waiting": true, "in_progress": true, "ended": true,
	"expired": true, "cancelled": true, "clinician": true, "client": true,
	"app.tenant_id": true,
}

func sqlFiles(t *testing.T) map[string]string {
	t.Helper()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	files := map[string]string{}
	for _, e := range entries {
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatalf("read %q: %v", e.Name(), err)
		}
		files[e.Name()] = string(b)
	}
	return files
}

func TestVersionsInRangeAndPaired(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	want := []struct {
		v    int64
		name string
	}{{7001, "telehealth_visits"}, {7002, "telehealth_join_tokens"}}
	if len(migs) != len(want) {
		t.Fatalf("%d migrations, want %d", len(migs), len(want))
	}
	for i, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion {
			t.Errorf("version %d outside 7001-7999", m.Version)
		}
		if m.Version != want[i].v || m.Name != want[i].name {
			t.Errorf("migration %d is %d_%s, want %d_%s", i, m.Version, m.Name, want[i].v, want[i].name)
		}
		if strings.TrimSpace(m.UpSQL) == "" || strings.TrimSpace(m.DownSQL) == "" {
			t.Errorf("%d has an empty up or down", m.Version)
		}
	}
}

func TestEveryTableIsTenantIsolated(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
			table := m[1]
			for _, need := range []string{
				"ALTER TABLE " + table + " ENABLE ROW LEVEL SECURITY;",
				"ALTER TABLE " + table + " FORCE ROW LEVEL SECURITY;",
				"CREATE POLICY tenant_isolation ON " + table + " FOR ALL",
				"USING (tenant_id = current_setting('app.tenant_id')::uuid)",
				"WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);",
			} {
				if !strings.Contains(sql, need) {
					t.Errorf("%s: table %s lacks %q", name, table, need)
				}
			}
		}
	}
}

func TestNoDeleteGrantAndNoData(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		for _, g := range grantRE.FindAllStringSubmatch(sql, -1) {
			if strings.Contains(strings.ToUpper(g[1]), "DELETE") || strings.Contains(strings.ToUpper(g[1]), "ALL") {
				t.Errorf("%s grants %q", name, g[1])
			}
		}
		if strings.Contains(strings.ToUpper(sql), "INSERT INTO") {
			t.Errorf("%s inserts data", name)
		}
		for _, lit := range quotedLitRE.FindAllStringSubmatch(sql, -1) {
			if !allowedLiterals[lit[1]] {
				t.Errorf("%s holds the literal %q", name, lit[1])
			}
		}
	}
}

func TestAppointmentIDHasNoForeignKey(t *testing.T) {
	sql := sqlFiles(t)["7001_telehealth_visits.up.sql"]
	for _, line := range strings.Split(sql, "\n") {
		if strings.Contains(line, "appointment_id uuid") && strings.Contains(strings.ToUpper(line), "REFERENCES") {
			t.Fatal("appointment_id references another module's table")
		}
	}
	if strings.Contains(sql, "appointments (") {
		t.Fatal("7001 names Scheduling's appointments table")
	}
}

func TestMergesWithCoreAndScheduling(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, schedmigrations.FS, FS)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if _, err := migrate.FromFS(merged); err != nil {
		t.Fatalf("FromFS(merged): %v", err)
	}
}
