package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// This module owns versions 6001-6999.
const (
	minVersion = int64(6001)
	maxVersion = int64(6999)
)

var (
	quotedLitRE = regexp.MustCompile(`'([^']*)'`)
	insertRE    = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
)

// allowedLiterals are the only quoted literals the files may hold: the
// outcome values, the key pattern and the tenant policy's setting key. This
// module's files carry no data.
var allowedLiterals = map[string]bool{
	"sent":                    true,
	"no_address":              true,
	"refused":                 true,
	"failed":                  true,
	"^[A-Za-z0-9_.:-]{1,64}$": true,
	"app.tenant_id":           true,
}

func TestVersionsInRangeAndPaired(t *testing.T) {
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) == 0 {
		t.Fatal("no migrations")
	}
	for _, m := range migs {
		if m.Version < minVersion || m.Version > maxVersion {
			t.Errorf("version %d is outside %d-%d", m.Version, minVersion, maxVersion)
		}
	}
	if _, err := migrate.Merge(coremigrations.FS, FS); err != nil {
		t.Fatalf("merging with the core: %v", err)
	}
}

func TestNoDataInMigrations(t *testing.T) {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		sql := string(b)
		if insertRE.MatchString(sql) {
			t.Errorf("%s inserts data", e.Name())
		}
		for _, m := range quotedLitRE.FindAllStringSubmatch(sql, -1) {
			if !allowedLiterals[m[1]] {
				t.Errorf("%s holds an unexpected literal", e.Name())
			}
		}
		if strings.HasSuffix(e.Name(), ".up.sql") && !strings.Contains(sql, "FORCE ROW LEVEL SECURITY") {
			t.Errorf("%s does not force row level security", e.Name())
		}
	}
}
