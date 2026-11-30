package migrations

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// The version range this module owns, per internal/migrate's documented
// allocation: core 0001-0999, then each module its thousand; the portal 8001-8999.
const (
	minVersion = int64(8001)
	maxVersion = int64(8999)
)

var (
	fileNameRE    = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+.+?\bTO\s+[^;]+;`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	emailLitRE    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	phoneLitRE    = regexp.MustCompile(`\+?\d[\d\s().-]{6,}\d`)
	insertDataRE  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
)

// allowedLiterals are the only single-quoted string literals any migration
// file of this module may contain: the status check values and the
// current_setting key of the tenant policy. Anything else in quotes could
// only be a data value, and this module's files carry no data.
var allowedLiterals = map[string]bool{
	"intake":        true,
	"pending":       true,
	"confirmed":     true,
	"declined":      true,
	"8 hours":       true,
	"app.tenant_id": true,
	// 8006: the intake purpose key, the two verifiers and the purpose
	// key shape.
	"portal.intake": true,
	"birth_date":    true,
	"none":          true,
	`^[a-z][a-z0-9]{1,30}\.[a-z][a-z0-9_]{1,40}$`: true,
}

// insertOnly names the tables whose rows are final once written: the app
// role gets SELECT and INSERT only (a form version and a submission never
// change).
var insertOnly = map[string]bool{"portal_forms": true, "portal_submissions": true}

// alterOnly names the versions that change an existing table and create none
// (8005 renames a column to its neutral name, plan v2; 8006 makes links
// generic: subject, ref, purpose key and verifier; 8007 drops the intake
// tables).
var alterOnly = map[int64]bool{8005: true, 8006: true, 8007: true}

func loadMigrations(t *testing.T) []migrate.Migration {
	t.Helper()
	migs, err := migrate.FromFS(FS)
	if err != nil {
		t.Fatalf("migrate.FromFS(FS): %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("migrate.FromFS(FS) returned no migrations")
	}
	return migs
}

func sqlFiles(t *testing.T) map[string]string {
	t.Helper()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatalf("read embedded migration directory: %v", err)
	}
	files := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		sql, err := fs.ReadFile(FS, entry.Name())
		if err != nil {
			t.Fatalf("read %q: %v", entry.Name(), err)
		}
		files[entry.Name()] = string(sql)
	}
	if len(files) == 0 {
		t.Fatal("embedded migration directory holds no .sql files")
	}
	return files
}

func createdTables(sql string) []string {
	var tables []string
	for _, match := range createTableRE.FindAllStringSubmatch(sql, -1) {
		tables = append(tables, match[1])
	}
	return tables
}

func TestFromFSAcceptsSet(t *testing.T) {
	migs := loadMigrations(t)
	for _, mig := range migs {
		if mig.Name == "" {
			t.Errorf("version %d has an empty name", mig.Version)
		}
		if strings.TrimSpace(mig.UpSQL) == "" {
			t.Errorf("version %d (%s) has empty up SQL", mig.Version, mig.Name)
		}
		if strings.TrimSpace(mig.DownSQL) == "" {
			t.Errorf("version %d (%s) has empty down SQL", mig.Version, mig.Name)
		}
	}
}

func TestVersionsAreInModuleRange(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		if mig.Version < minVersion || mig.Version > maxVersion {
			t.Errorf("version %d (%s) is outside this module's range %d-%d",
				mig.Version, mig.Name, minVersion, maxVersion)
		}
	}
}

func TestEveryUpFileHasDownFile(t *testing.T) {
	files := sqlFiles(t)
	for name := range files {
		if fileNameRE.FindStringSubmatch(name) == nil {
			t.Errorf("file %q does not match the migration file name pattern", name)
			continue
		}
		var want string
		switch {
		case strings.HasSuffix(name, ".up.sql"):
			want = strings.TrimSuffix(name, ".up.sql") + ".down.sql"
		case strings.HasSuffix(name, ".down.sql"):
			want = strings.TrimSuffix(name, ".down.sql") + ".up.sql"
		default:
			t.Errorf("file %q is neither an up nor a down file", name)
			continue
		}
		if _, ok := sqlFiles(t)[want]; !ok {
			t.Errorf("file %q has no counterpart %q", name, want)
		}
	}
}

func TestNumberingIsContiguousFrom8001(t *testing.T) {
	migs := loadMigrations(t)
	for i, mig := range migs {
		want := minVersion + int64(i)
		if mig.Version != want {
			t.Errorf("migration %d has version %d, want contiguous numbering %d, %d, ... from %d",
				i, mig.Version, want, want+1, minVersion)
		}
	}
}

func TestEveryTableHasRLSAndPolicy(t *testing.T) {
	policyFmt := "CREATE POLICY tenant_isolation ON %s FOR ALL\n" +
		"    USING (tenant_id = current_setting('app.tenant_id')::uuid)\n" +
		"    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);"
	for _, mig := range loadMigrations(t) {
		tables := createdTables(mig.UpSQL)
		if len(tables) == 0 && !alterOnly[mig.Version] {
			t.Errorf("version %d (%s) creates no table", mig.Version, mig.Name)
		}
		for _, table := range tables {
			for _, want := range []string{
				fmt.Sprintf("ALTER TABLE %s ENABLE ROW LEVEL SECURITY;", table),
				fmt.Sprintf("ALTER TABLE %s FORCE ROW LEVEL SECURITY;", table),
				fmt.Sprintf(policyFmt, table),
			} {
				if !strings.Contains(mig.UpSQL, want) {
					t.Errorf("version %d (%s) is missing for table %s:\n%s", mig.Version, mig.Name, table, want)
				}
			}
		}
	}
}

func TestGrantsLiveWithTheirTable(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			want := fmt.Sprintf("GRANT SELECT, INSERT, UPDATE ON %s TO newmill_app;", table)
			if insertOnly[table] {
				want = fmt.Sprintf("GRANT SELECT, INSERT ON %s TO newmill_app;", table)
			}
			if !strings.Contains(mig.UpSQL, want) {
				t.Errorf("version %d (%s) does not grant SELECT, INSERT, UPDATE on %s to newmill_app in the same file",
					mig.Version, mig.Name, table)
			}
		}
	}
}

func TestNoFileGrantsDelete(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, dir := range []struct {
			name string
			sql  string
		}{{"up", mig.UpSQL}, {"down", mig.DownSQL}} {
			for _, match := range grantRE.FindAllStringSubmatch(dir.sql, -1) {
				for _, priv := range strings.Split(match[1], ",") {
					priv = strings.ToUpper(strings.TrimSpace(priv))
					switch priv {
					case "SELECT", "INSERT", "UPDATE":
					default:
						t.Errorf("version %d (%s) %s file grants %q; newmill_app may hold only SELECT, INSERT and UPDATE",
							mig.Version, mig.Name, dir.name, priv)
					}
				}
			}
		}
	}
}

func TestNoLiteralPersonalValues(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		for _, match := range quotedLitRE.FindAllStringSubmatch(sql, -1) {
			if !allowedLiterals[match[1]] {
				t.Errorf("file %s holds string literal %q; migration files carry no name, email or phone values", name, match[1])
			}
		}
		if found := emailLitRE.FindString(sql); found != "" {
			t.Errorf("file %s holds an email-looking value %q", name, found)
		}
		if found := phoneLitRE.FindString(sql); found != "" {
			t.Errorf("file %s holds a phone-looking value %q", name, found)
		}
		if insertDataRE.MatchString(sql) {
			t.Errorf("file %s writes data rows; migration files create schema only", name)
		}
	}
}

func TestDownDropsUpTables(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			want := fmt.Sprintf("DROP TABLE %s;", table)
			if !strings.Contains(mig.DownSQL, want) {
				t.Errorf("version %d (%s) down file does not drop table %s", mig.Version, mig.Name, table)
			}
		}
	}
}

// TestMergesWithCoreMigrations checks that this module's files and the core's
// merge into one set internal/migrate can order on its own: every core version
// first, in the core's own order, then this module's 8001 to 8006, with
// no version appearing twice. The core's migrations are imported under a
// different name because both packages are called migrations.
func TestMergesWithCoreMigrations(t *testing.T) {
	coreFS := coremigrations.FS
	merged, err := migrate.Merge(coreFS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core FS, module FS): %v", err)
	}
	coreMigs, err := migrate.FromFS(coreFS)
	if err != nil {
		t.Fatalf("migrate.FromFS(core FS): %v", err)
	}
	if len(coreMigs) == 0 {
		t.Fatal("migrate.FromFS(core FS) returned no migrations")
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("migrate.FromFS(merged FS): %v", err)
	}

	seen := make(map[int64]bool, len(migs))
	got := make([]int64, 0, len(migs))
	for _, mig := range migs {
		if seen[mig.Version] {
			t.Errorf("version %d appears twice in the merged set", mig.Version)
			continue
		}
		seen[mig.Version] = true
		got = append(got, mig.Version)
	}

	own := make([]int64, 0, 6)
	for _, mig := range loadMigrations(t) {
		own = append(own, mig.Version)
	}
	if wantOwn := []int64{minVersion, minVersion + 1, minVersion + 2, minVersion + 3, minVersion + 4, minVersion + 5, minVersion + 6}; !slices.Equal(own, wantOwn) {
		t.Fatalf("this module's versions = %v, want %v", own, wantOwn)
	}

	want := make([]int64, 0, len(coreMigs)+len(own))
	for _, mig := range coreMigs {
		if mig.Version >= minVersion {
			t.Errorf("core version %d is not below this module's range starting at %d", mig.Version, minVersion)
		}
		want = append(want, mig.Version)
	}
	want = append(want, own...)

	if len(got) != len(want) {
		t.Fatalf("merged set holds %d versions %v, want %d of them: %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("merged version at position %d = %d, want %d: every core version first, then %v",
				i, got[i], want[i], own)
		}
	}
}
