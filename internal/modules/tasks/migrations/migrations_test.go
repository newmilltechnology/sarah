package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// This module owns versions 13001-13999.
const (
	minVersion = int64(13001)
	maxVersion = int64(13999)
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
	want := []string{"vendors", "vendor_members", "work_items", "work_item_comments"}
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
	if tables != 4 {
		t.Errorf("%d tables, want 4", tables)
	}
}

// No key points into another module's tables (core, 2026-11-23): only the
// core's tenants and users, and this module's own tables.
func TestNoKeysIntoOtherModules(t *testing.T) {
	own := map[string]bool{"tenants": true, "users": true, "vendors": true, "work_items": true}
	for name, sql := range sqlFiles(t) {
		for _, m := range referencesRE.FindAllStringSubmatch(sql, -1) {
			if !own[m[1]] {
				t.Errorf("%s references %s", name, m[1])
			}
		}
	}
}

// Comments change only by erasure.
func TestCommentsChangeOnlyByErasure(t *testing.T) {
	sql := sqlFiles(t)["13004_work_item_comments.up.sql"]
	if !strings.Contains(sql, "GRANT SELECT, INSERT ON work_item_comments TO newmill_app;") ||
		!strings.Contains(sql, "GRANT UPDATE (body, erased_at) ON work_item_comments TO newmill_app;") {
		t.Error("work_item_comments grants more than insert and erase")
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
	if last := migs[len(migs)-1]; last.Version != 13004 {
		t.Errorf("last merged version %d", last.Version)
	}
}
