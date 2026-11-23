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
// allocation: core 0001-0999, clientrecord 1001-1999, scheduling 2001-2999.
const (
	minVersion = int64(2001)
	maxVersion = int64(2999)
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
// file of this module may contain: the appointment status values, the
// availability exception kinds, the eight-hour interval and the
// current_setting key of the tenant policy. Anything else in quotes could
// only be a data value, and this module's files carry no data.
var allowedLiterals = map[string]bool{
	"booked":         true,
	"confirmed":      true,
	"cancelled":      true,
	"late_cancelled": true,
	"no_show":        true,
	"attended":       true,
	"off":            true,
	"extra":          true,
	"8 hours":        true,
	"app.tenant_id":  true,
}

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
		if _, ok := files[want]; !ok {
			t.Errorf("file %q has no counterpart %q", name, want)
		}
	}
}

func TestNumberingIsContiguousFrom2001(t *testing.T) {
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
		if len(tables) == 0 && !renameOnly(mig.UpSQL) {
			t.Errorf("version %d (%s) creates no table and is not a rename", mig.Version, mig.Name)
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

// renameOnly reports whether sql, comments aside, is only ALTER TABLE or
// ALTER INDEX statements that RENAME: such a migration (2006) creates no
// table, so it needs no policy or grant of its own.
func renameOnly(sql string) bool {
	n := 0
	for _, stmt := range strings.Split(sql, ";") {
		var lines []string
		for _, line := range strings.Split(stmt, "\n") {
			if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "--") {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			continue
		}
		s := strings.Join(lines, " ")
		if !(strings.HasPrefix(s, "ALTER TABLE ") || strings.HasPrefix(s, "ALTER INDEX ")) || !strings.Contains(s, " RENAME ") {
			return false
		}
		n++
	}
	return n > 0
}

func TestGrantsLiveWithTheirTable(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			want := fmt.Sprintf("GRANT SELECT, INSERT, UPDATE ON %s TO newmill_app;", table)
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

// TestAppointmentsClientRefHasNoForeignKey checks that the appointments table
// stores the customer reference (client_ref, renamed customer_ref by 2006) by
// value but never declares a foreign key to Client Record:
// scheduling must not depend on Client Record at the database level.
func TestAppointmentsClientRefHasNoForeignKey(t *testing.T) {
	found := false
	for _, mig := range loadMigrations(t) {
		if mig.Name != "appointments" {
			continue
		}
		found = true
		for _, line := range strings.Split(mig.UpSQL, "\n") {
			if (strings.Contains(line, "client_ref") || strings.Contains(line, "customer_ref")) && strings.Contains(line, "REFERENCES") {
				t.Errorf("version %d (%s) gives the customer reference a REFERENCES clause: %s",
					mig.Version, mig.Name, strings.TrimSpace(line))
			}
		}
	}
	if !found {
		t.Error("no appointments migration found")
	}
}

// TestMergesWithCoreMigrations checks that this module's files and the core's
// merge into one set internal/migrate can order on its own: every core version
// first, in the core's own order, then this module's 2001 through 2006, with
// no version appearing twice.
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
	if wantOwn := []int64{minVersion, minVersion + 1, minVersion + 2, minVersion + 3, minVersion + 4, minVersion + 5}; !slices.Equal(own, wantOwn) {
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
