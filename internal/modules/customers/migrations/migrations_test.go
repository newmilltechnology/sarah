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
// allocation: core 0001-0999, customers 1001-1999, scheduling 2001-2999.
const (
	minVersion = int64(1001)
	maxVersion = int64(1999)
)

var (
	fileNameRE    = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+.+?\bTO\s+[^;]+;`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	emailLitRE    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	phoneLitRE    = regexp.MustCompile(`\+?\d[\d\s().-]{6,}\d`)
	insertDataRE  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
	// lineCommentRE strips "--" comments, whose prose may hold an apostrophe.
	lineCommentRE = regexp.MustCompile(`--[^\n]*`)
)

// allowedLiterals are the only single-quoted string literals any migration
// file of this module may contain: the status check values and the
// current_setting key of the tenant policy. Anything else in quotes could
// only be a data value, and this module's files carry no data.
var allowedLiterals = map[string]bool{
	"active":        true,
	"discharged":    true, // 1001, and 1006 which moves it to inactive
	"inactive":      true,
	"archived":      true,
	"app.tenant_id": true,
	"session":       true,
	"addendum":      true,
	"free":          true, // 1005: the client_notes.format values
	"soap":          true,
	"dap":           true,
	"birp":          true,
}

// insertOnly names the tables whose rows are final once written: the app
// role gets SELECT and INSERT only (client_notes: a saved note is never
// changed; a correction is an addendum).
var insertOnly = map[string]bool{"client_notes": true}

// alterTableRE finds the tables a migration adds columns to.
var alterTableRE = regexp.MustCompile(`(?i)\bALTER TABLE (\w+)\s+ADD COLUMN`)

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

// wantVersions are this module's versions. 1004 and 1005 moved to the
// clinical layer (18001, 18002) and are never reused, so a database that
// applied them under the old numbers is not skipped past 1006 and 1007.
var wantVersions = []int64{1001, 1002, 1003, 1006, 1007}

func TestNumberingIsContiguousFrom1001(t *testing.T) {
	var got []int64
	for _, mig := range loadMigrations(t) {
		got = append(got, mig.Version)
	}
	if !slices.Equal(got, wantVersions) {
		t.Errorf("versions = %v, want %v (1004 and 1005 retired)", got, wantVersions)
	}
}

func TestEveryTableHasRLSAndPolicy(t *testing.T) {
	policyFmt := "CREATE POLICY tenant_isolation ON %s FOR ALL\n" +
		"    USING (tenant_id = current_setting('app.tenant_id')::uuid)\n" +
		"    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);"
	created := map[string]bool{}
	for _, mig := range loadMigrations(t) {
		tables := createdTables(mig.UpSQL)
		if len(tables) == 0 {
			// A migration that creates no table may only add columns to a
			// table this module created earlier, and grants nothing.
			altered := alterTableRE.FindAllStringSubmatch(mig.UpSQL, -1)
			if len(altered) == 0 {
				t.Errorf("version %d (%s) creates no table and adds no column", mig.Version, mig.Name)
			}
			for _, m := range altered {
				if !created[m[1]] {
					t.Errorf("version %d (%s) alters %s, which this module did not create earlier", mig.Version, mig.Name, m[1])
				}
			}
			if grantRE.MatchString(mig.UpSQL) {
				t.Errorf("version %d (%s) adds columns and also grants; grants live with their table", mig.Version, mig.Name)
			}
		}
		for _, table := range tables {
			created[table] = true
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
		for _, match := range quotedLitRE.FindAllStringSubmatch(lineCommentRE.ReplaceAllString(sql, ""), -1) {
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
// first, in the core's own order, then this module's 1001 to 1003, with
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

	own := make([]int64, 0, 3)
	for _, mig := range loadMigrations(t) {
		own = append(own, mig.Version)
	}
	if wantOwn := wantVersions; !slices.Equal(own, wantOwn) {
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
