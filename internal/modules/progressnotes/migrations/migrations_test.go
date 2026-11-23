package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	clinicalmigrations "newmill-platform/internal/modules/clinical/migrations"
	clientmigrations "newmill-platform/internal/modules/customers/migrations"
	schedmigrations "newmill-platform/internal/modules/scheduling/migrations"
	coremigrations "newmill-platform/server/migrations"
)

// The version range this module owns.
const (
	minVersion = int64(19001)
	maxVersion = int64(19999)
)

var (
	fileNameRE = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	grantRE    = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+newmill_app;`)
	insertRE   = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
)

func sqlFiles(t *testing.T) map[string]string {
	t.Helper()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestFilesPairAndStayInRange(t *testing.T) {
	files := sqlFiles(t)
	if len(files) == 0 {
		t.Fatal("no migrations embedded")
	}
	ups, downs := map[string]bool{}, map[string]bool{}
	for name := range files {
		m := fileNameRE.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s is not NNNN_name.(up|down).sql", name)
			continue
		}
		if m[3] == "up" {
			ups[m[1]+"_"+m[2]] = true
		} else {
			downs[m[1]+"_"+m[2]] = true
		}
	}
	for k := range ups {
		if !downs[k] {
			t.Errorf("%s has no down", k)
		}
	}
	for k := range downs {
		if !ups[k] {
			t.Errorf("%s has no up", k)
		}
	}
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	if len(migs) != 2 {
		t.Fatalf("%d migrations, want 2", len(migs))
	}
	for _, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion {
			t.Errorf("version %d outside %d-%d", m.Version, minVersion, maxVersion)
		}
	}
}

func TestMergesWithCoreAndModules(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, clientmigrations.FS, schedmigrations.FS, clinicalmigrations.FS, FS)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}
	var saw18001, saw19001, saw19002 bool
	for i, m := range migs {
		if i > 0 && m.Version <= migs[i-1].Version {
			t.Fatalf("migration %d out of order", m.Version)
		}
		if m.Version == 19001 && !saw18001 {
			t.Fatal("19001 would run before 18001")
		}
		saw18001 = saw18001 || m.Version == 18001
		saw19001 = saw19001 || m.Version == 19001
		saw19002 = saw19002 || m.Version == 19002
	}
	if !saw18001 || !saw19001 || !saw19002 {
		t.Fatal("a migration is missing from the merged set")
	}
}

func TestGrantsAndNoData(t *testing.T) {
	files := sqlFiles(t)
	want := map[string]string{
		"psychotherapy_notes":  "SELECT, INSERT",
		"progress_note_drafts": "SELECT, INSERT, UPDATE",
	}
	got := map[string]string{}
	for name, body := range files {
		if insertRE.MatchString(body) {
			t.Errorf("%s inserts data", name)
		}
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		for _, m := range grantRE.FindAllStringSubmatch(body, -1) {
			got[m[2]] = m[1]
		}
	}
	for table, privs := range want {
		if got[table] != privs {
			t.Errorf("grant on %s = %q, want %q", table, got[table], privs)
		}
	}
	if len(got) != len(want) {
		t.Errorf("grants = %v", got)
	}
	deleteRE := regexp.MustCompile(`(?i)\bGRANT\b[^;]*\bDELETE\b`)
	for name, body := range files {
		if deleteRE.MatchString(body) {
			t.Errorf("%s grants DELETE", name)
		}
		if regexp.MustCompile(`(?i)\b(ALTER|DROP)\s+TABLE\s+client_notes\b`).MatchString(body) {
			t.Errorf("%s changes client_notes, which belongs to Client Record", name)
		}
	}
	up := files["19001_psychotherapy_notes.up.sql"]
	for _, must := range []string{"ENABLE ROW LEVEL SECURITY", "FORCE ROW LEVEL SECURITY", "CREATE POLICY tenant_isolation", "dek_enc bytea NOT NULL", "body_enc bytea NOT NULL"} {
		if !strings.Contains(up, must) {
			t.Errorf("19001 lacks %q", must)
		}
	}
	if strings.Contains(strings.ToLower(up), "body text") {
		t.Error("19001 stores a body in clear text")
	}
}
