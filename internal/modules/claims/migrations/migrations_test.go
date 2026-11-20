package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// The version range this module owns: 9001-9999, reserved for claims.
const (
	minVersion = int64(9001)
	maxVersion = int64(9999)
)

var (
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+newmill_app;`)
	insertDataRE  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	emailLitRE    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
)

func files(t *testing.T) map[string]string {
	t.Helper()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestVersionsInRangeWithDowns(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("no migrations")
	}
	for i, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion {
			t.Errorf("version %d outside 9001-9999", m.Version)
		}
		if want := minVersion + int64(i); m.Version != want {
			t.Errorf("migration %d is version %d; want %d, numbered from 9001 with no gaps", i, m.Version, want)
		}
	}
	f := files(t)
	for name := range f {
		if strings.HasSuffix(name, ".up.sql") {
			if _, ok := f[strings.TrimSuffix(name, ".up.sql")+".down.sql"]; !ok {
				t.Errorf("%s has no down", name)
			}
		}
	}
}

func TestMergesAfterCore(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatal(err)
	}
	own, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) == 0 {
		t.Fatal("no migrations")
	}
	if last, want := migs[len(migs)-1].Version, own[len(own)-1].Version; last != want {
		t.Fatalf("last merged version = %d; want this module's last, %d", last, want)
	}
}

func TestEveryTableIsTenantScoped(t *testing.T) {
	for name, sql := range files(t) {
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
			table := m[1]
			for _, want := range []string{
				"ALTER TABLE " + table + " ENABLE ROW LEVEL SECURITY;",
				"ALTER TABLE " + table + " FORCE ROW LEVEL SECURITY;",
				"CREATE POLICY tenant_isolation ON " + table + " FOR ALL",
			} {
				if !strings.Contains(sql, want) {
					t.Errorf("%s: %s lacks %q", name, table, want)
				}
			}
			if !regexp.MustCompile(`(?s)CREATE TABLE ` + table + ` \(.*?tenant_id uuid NOT NULL REFERENCES tenants \(id\)`).MatchString(sql) {
				t.Errorf("%s: %s has no tenant_id", name, table)
			}
		}
	}
}

func TestGrantsNeverDeleteExceptDraftLines(t *testing.T) {
	created := map[string]bool{}
	granted := map[string]int{}
	for name, sql := range files(t) {
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
			created[m[1]] = true
		}
		for _, g := range grantRE.FindAllStringSubmatch(sql, -1) {
			privs, table := strings.ToUpper(g[1]), g[2]
			granted[table]++
			if strings.Contains(privs, "TRUNCATE") || strings.Contains(privs, "ALL") {
				t.Errorf("%s: %s grants %s", name, table, privs)
			}
			if strings.Contains(privs, "DELETE") && table != "claim_lines" {
				t.Errorf("%s: %s grants DELETE", name, table)
			}
			if (table == "claim_remittances" || table == "claim_submissions") && strings.Contains(privs, "UPDATE") {
				t.Errorf("%s: %s is insert-only but grants UPDATE", name, table)
			}
		}
	}
	if len(created) == 0 {
		t.Fatal("no CREATE TABLE found")
	}
	// One grant to newmill_app per table this module creates, and none on a
	// table it does not create.
	for table := range created {
		if granted[table] != 1 {
			t.Errorf("%s has %d grants to newmill_app, want 1", table, granted[table])
		}
	}
	for table := range granted {
		if !created[table] {
			t.Errorf("grant on %s, which no claims migration creates", table)
		}
	}
}

func TestNoDataInMigrations(t *testing.T) {
	for name, sql := range files(t) {
		if insertDataRE.MatchString(sql) {
			t.Errorf("%s inserts data", name)
		}
		code := regexp.MustCompile(`--[^\n]*`).ReplaceAllString(sql, "")
		for _, m := range quotedLitRE.FindAllStringSubmatch(code, -1) {
			if strings.Contains(strings.ToUpper(m[1]), "SYNTH") || emailLitRE.MatchString(m[1]) {
				t.Errorf("%s holds a data literal", name)
			}
		}
	}
}
