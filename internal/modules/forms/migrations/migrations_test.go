package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// The version range this module owns, assigned by core on 2026-11-23.
const (
	minVersion = int64(15001)
	maxVersion = int64(15999)
)

var (
	fileNameRE  = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	grantRE     = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+(\w+);`)
	referenceRE = regexp.MustCompile(`(?i)\bREFERENCES\s+(\w+)`)
	tableRE     = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
)

func readAll(t *testing.T) map[string]string {
	t.Helper()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestVersionsInRangeAndPaired(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("migrate.FromFS: %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("no migrations")
	}
	for _, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion {
			t.Errorf("version %d outside %d-%d", m.Version, minVersion, maxVersion)
		}
	}
	files := readAll(t)
	for name := range files {
		m := fileNameRE.FindStringSubmatch(name)
		if m == nil {
			if name != "embed.go" && !strings.HasSuffix(name, "_test.go") {
				t.Errorf("unexpected file %s", name)
			}
			continue
		}
		other := m[1] + "_" + m[2] + ".down.sql"
		if m[3] == "down" {
			other = m[1] + "_" + m[2] + ".up.sql"
		}
		if _, ok := files[other]; !ok {
			t.Errorf("%s has no pair", name)
		}
	}
	if _, err := migrate.Merge(coremigrations.FS, FS); err != nil {
		t.Fatalf("does not merge with the core: %v", err)
	}
}

func TestGrantsAndReferences(t *testing.T) {
	want := map[string]string{
		"forms_templates":  "SELECT, INSERT|UPDATE (status, draft, draft_by, draft_at)",
		"forms_versions":   "SELECT, INSERT",
		"forms_responses":  "SELECT, INSERT|UPDATE (answers_sealed, status, submitted_at, signed_at, voided_by, voided_at, void_reason)",
		"forms_signatures": "SELECT, INSERT|UPDATE (pdf_document_id, pdf_sha256)",
	}
	got := map[string][]string{}
	tables := map[string]bool{}
	for name, body := range readAll(t) {
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		if regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`).MatchString(body) {
			t.Errorf("%s inserts data", name)
		}
		if regexp.MustCompile(`(?i)\bDELETE\b|\bTRUNCATE\b`).MatchString(body) {
			t.Errorf("%s grants or runs a delete", name)
		}
		for _, m := range tableRE.FindAllStringSubmatch(body, -1) {
			tables[m[1]] = true
		}
		for _, m := range grantRE.FindAllStringSubmatch(body, -1) {
			if m[3] != "newmill_app" {
				t.Errorf("grant to %s", m[3])
			}
			got[m[2]] = append(got[m[2]], strings.Join(strings.Fields(m[1]), " "))
		}
		for _, m := range referenceRE.FindAllStringSubmatch(body, -1) {
			// Only the core's tenants table and this module's own tables:
			// no foreign key reaches another module.
			if m[1] != "tenants" && !strings.HasPrefix(m[1], "forms_") {
				t.Errorf("reference to %s", m[1])
			}
		}
	}
	for table, g := range want {
		if strings.Join(got[table], "|") != g {
			t.Errorf("grants on %s = %q, want %q", table, strings.Join(got[table], "|"), g)
		}
		if !tables[table] {
			t.Errorf("table %s missing", table)
		}
	}
	if len(got) != len(want) || len(tables) != len(want) {
		t.Errorf("tables %v, grants %v", tables, got)
	}
}
