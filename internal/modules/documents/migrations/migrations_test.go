package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// This module owns versions 11001-11999.
const (
	minVersion = int64(11001)
	maxVersion = int64(11999)
)

var (
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+newmill_app;`)
	referencesRE  = regexp.MustCompile(`(?i)\bREFERENCES\s+(\w+)`)
)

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
	want := []string{"documents", "erase_owned", "erase_by_ref"}
	if len(migs) != len(want) {
		t.Fatalf("%d migrations, want %d", len(migs), len(want))
	}
	for i, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion || m.Version != minVersion+int64(i) || m.Name != want[i] {
			t.Errorf("migration %d is %d_%s", i, m.Version, m.Name)
		}
		if strings.TrimSpace(m.UpSQL) == "" || strings.TrimSpace(m.DownSQL) == "" {
			t.Errorf("%d has an empty up or down", m.Version)
		}
	}
}

// Every table carries tenant_id, forced row level security and the tenant
// policy, and is granted to newmill_app without DELETE.
func TestEveryTableIsTenantIsolated(t *testing.T) {
	tables := 0
	for name, sql := range sqlFiles(t) {
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		grants := map[string]string{}
		for _, g := range grantRE.FindAllStringSubmatch(sql, -1) {
			grants[g[2]] += " " + strings.ToUpper(g[1])
		}
		for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
			tbl := m[1]
			tables++
			for _, want := range []string{
				"tenant_id uuid NOT NULL REFERENCES tenants (id)",
				"ALTER TABLE " + tbl + " ENABLE ROW LEVEL SECURITY;",
				"ALTER TABLE " + tbl + " FORCE ROW LEVEL SECURITY;",
				"CREATE POLICY tenant_isolation ON " + tbl + " FOR ALL",
				"synthetic boolean NOT NULL CHECK (synthetic)",
			} {
				if !strings.Contains(sql, want) {
					t.Errorf("%s: %s lacks %q", name, tbl, want)
				}
			}
			g, ok := grants[tbl]
			if !ok {
				t.Errorf("%s: %s is not granted to newmill_app", name, tbl)
			}
			if strings.Contains(g, "DELETE") || strings.Contains(g, "ALL") || strings.Contains(g, "TRUNCATE") {
				t.Errorf("%s: %s grants %s", name, tbl, g)
			}
		}
	}
	if tables != 1 {
		t.Errorf("%d tables, want 1", tables)
	}
}

// No key points into another module's tables: only the core's tenants and
// users.
func TestNoKeysIntoOtherModules(t *testing.T) {
	own := map[string]bool{"tenants": true, "users": true}
	for name, sql := range sqlFiles(t) {
		for _, m := range referencesRE.FindAllStringSubmatch(sql, -1) {
			if !own[m[1]] {
				t.Errorf("%s references %s", name, m[1])
			}
		}
	}
}

// A row changes only by attaching its upload and by erasure, and erasure
// keeps the title rule.
func TestRowsChangeOnlyByAttachAndErasure(t *testing.T) {
	sql := sqlFiles(t)["11001_documents.up.sql"]
	for _, want := range []string{
		"GRANT SELECT, INSERT ON documents TO newmill_app;",
		"GRANT UPDATE (upload_id, title, erased_by, erased_at) ON documents TO newmill_app;",
		"(erased_at IS NULL OR title = 'Erased document')",
		"owner_id text NOT NULL CHECK (owner_id ~ '^[A-Za-z0-9_-]{1,128}$')",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("11001 lacks %q", want)
		}
	}
	if n := len(grantRE.FindAllString(sql, -1)); n != 2 {
		t.Errorf("%d grants, want 2", n)
	}
}

// 11002 grants only the two new columns, keeps one of erased_by and
// erased_by_job on an erased row, and ties file_erased_at to an erased row
// with an upload.
func TestEraseOwnedColumns(t *testing.T) {
	sql := sqlFiles(t)["11002_erase_owned.up.sql"]
	for _, want := range []string{
		"GRANT UPDATE (erased_by_job, file_erased_at) ON documents TO newmill_app;",
		"(erased_at IS NULL) = (erased_by IS NULL AND erased_by_job IS NULL)",
		"(erased_by IS NULL OR erased_by_job IS NULL)",
		"(erased_at IS NULL OR title = 'Erased document')",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("11002 lacks %q", want)
		}
	}
	if n := len(grantRE.FindAllString(sql, -1)); n != 1 {
		t.Errorf("%d grants, want 1", n)
	}
	if strings.Contains(strings.ToUpper(sql), "DELETE") {
		t.Error("11002 up deletes")
	}
}

// 11003 lets an erased document with no upload id record that its
// uploads are erased, and grants nothing.
func TestEraseByRefCheck(t *testing.T) {
	sql := sqlFiles(t)["11003_erase_by_ref.up.sql"]
	if !strings.Contains(sql, "CHECK (file_erased_at IS NULL OR erased_at IS NOT NULL)") {
		t.Error("11003 lacks the new file_erased_at check")
	}
	if up := strings.ToUpper(sql); strings.Contains(up, "GRANT") || strings.Contains(up, "DELETE") {
		t.Error("11003 grants or deletes")
	}
}

func TestMergesWithCore(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	if last := migs[len(migs)-1]; last.Version != 11003 {
		t.Errorf("last merged version %d", last.Version)
	}
}
