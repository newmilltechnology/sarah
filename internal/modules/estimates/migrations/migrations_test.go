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

// The version range this module owns: core 0001-0999, Client Record
// 1001-1999, Scheduling 2001-2999, progress notes 3001-3999, payments
// 4001-4999, estimates 5001-5999.
const (
	minVersion = int64(5001)
	maxVersion = int64(5999)
)

var (
	fileNameRE    = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+(\w+);`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	emailLitRE    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]+`)
	insertDataRE  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
)

// wantGrants is every grant to newmill_app, by table. No DELETE anywhere:
// fee entries are retired, estimates superseded, superbills written once.
var wantGrants = map[string]string{
	"fee_schedule":      "SELECT, INSERT, UPDATE",
	"billing_identity":  "SELECT, INSERT, UPDATE",
	"clinician_billing": "SELECT, INSERT, UPDATE",
	"client_self_pay":   "SELECT, INSERT, UPDATE",
	"gfe":               "SELECT, INSERT, UPDATE",
	"gfe_line":          "SELECT, INSERT, UPDATE",
	"superbill":         "SELECT, INSERT",
	"superbill_line":    "SELECT, INSERT",
}

// allowedLiterals are the only quoted literals the files may hold: format
// checks, enum values, defaults, the guard messages and the tenant setting.
var allowedLiterals = map[string]bool{
	`^([0-9]{5}|[0-9]{4}[FTU]|[A-V][0-9]{4})$`: true,
	`^[0-9]{10}$`:                           true,
	`^[0-9]{9}$`:                            true,
	`^[A-Z]{2}$`:                            true,
	`^[0-9]{5}(-[0-9]{4})?$`:                true,
	`^[0-9]{2}$`:                            true,
	`^[0-9A-Z]{9}X$`:                        true,
	`^[0-9a-f]{64}$`:                        true,
	"11":                                    true,
	"{}":                                    true,
	"12 months":                             true,
	"week":                                  true,
	"two_weeks":                             true,
	"month":                                 true,
	"draft":                                 true,
	"issued":                                true,
	"superseded":                            true,
	"paper":                                 true,
	"electronic":                            true,
	"status":                                true,
	"updated_at":                            true,
	"issued estimate is final":              true,
	"lines change only on a draft estimate": true,
	"app.tenant_id":                         true,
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
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		b, err := fs.ReadFile(FS, e.Name())
		if err != nil {
			t.Fatalf("read %q: %v", e.Name(), err)
		}
		files[e.Name()] = string(b)
	}
	return files
}

func createdTables(sql string) []string {
	var out []string
	for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestVersionsContiguousInRange(t *testing.T) {
	migs := loadMigrations(t)
	if len(migs) != 5 {
		t.Errorf("%d migrations, want 5", len(migs))
	}
	for i, mig := range migs {
		if mig.Version < minVersion || mig.Version > maxVersion {
			t.Errorf("version %d outside %d-%d", mig.Version, minVersion, maxVersion)
		}
		if mig.Version != minVersion+int64(i) {
			t.Errorf("migration %d has version %d, want %d", i, mig.Version, minVersion+int64(i))
		}
		if strings.TrimSpace(mig.UpSQL) == "" || strings.TrimSpace(mig.DownSQL) == "" {
			t.Errorf("version %d has an empty up or down file", mig.Version)
		}
	}
}

func TestEveryFileNamedAndPaired(t *testing.T) {
	files := sqlFiles(t)
	for name := range files {
		if fileNameRE.FindStringSubmatch(name) == nil {
			t.Errorf("file %q does not match the migration file name pattern", name)
			continue
		}
		pair := strings.Replace(name, ".up.sql", ".down.sql", 1)
		if strings.HasSuffix(name, ".down.sql") {
			pair = strings.Replace(name, ".down.sql", ".up.sql", 1)
		}
		if _, ok := files[pair]; !ok {
			t.Errorf("file %q has no counterpart %q", name, pair)
		}
	}
}

func TestEveryTableHasRLSAndPolicy(t *testing.T) {
	policyFmt := "CREATE POLICY tenant_isolation ON %s FOR ALL\n" +
		"    USING (tenant_id = current_setting('app.tenant_id')::uuid)\n" +
		"    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);"
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			for _, want := range []string{
				fmt.Sprintf("ALTER TABLE %s ENABLE ROW LEVEL SECURITY;", table),
				fmt.Sprintf("ALTER TABLE %s FORCE ROW LEVEL SECURITY;", table),
				fmt.Sprintf(policyFmt, table),
			} {
				if !strings.Contains(mig.UpSQL, want) {
					t.Errorf("version %d table %s is missing:\n%s", mig.Version, table, want)
				}
			}
		}
	}
}

func TestGrantsAreExactlyTheseAndNoDelete(t *testing.T) {
	got := map[string]string{}
	var tables []string
	for _, mig := range loadMigrations(t) {
		tables = append(tables, createdTables(mig.UpSQL)...)
		for _, m := range grantRE.FindAllStringSubmatch(mig.UpSQL, -1) {
			if m[3] != "newmill_app" {
				t.Errorf("version %d grants to %s", mig.Version, m[3])
			}
			if _, dup := got[m[2]]; dup {
				t.Errorf("table %s granted twice", m[2])
			}
			got[m[2]] = strings.Join(strings.Fields(m[1]), " ")
		}
		if strings.Contains(strings.ToUpper(mig.DownSQL), "GRANT") {
			t.Errorf("version %d down file grants", mig.Version)
		}
	}
	for table, want := range wantGrants {
		if got[table] != want {
			t.Errorf("grant on %s = %q, want %q", table, got[table], want)
		}
	}
	for table, g := range got {
		if _, ok := wantGrants[table]; !ok {
			t.Errorf("unexpected grant on %s: %s", table, g)
		}
		if strings.Contains(strings.ToUpper(g), "DELETE") {
			t.Errorf("table %s grants DELETE", table)
		}
	}
	slices.Sort(tables)
	want := []string{"billing_identity", "client_self_pay", "clinician_billing", "fee_schedule", "gfe", "gfe_line", "superbill", "superbill_line"}
	if !slices.Equal(tables, want) {
		t.Errorf("tables = %v, want %v", tables, want)
	}
}

func TestNoDataAndOnlyKnownLiterals(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		for _, m := range quotedLitRE.FindAllStringSubmatch(sql, -1) {
			if !allowedLiterals[m[1]] {
				t.Errorf("file %s holds string literal %q", name, m[1])
			}
		}
		if f := emailLitRE.FindString(sql); f != "" {
			t.Errorf("file %s holds an email-looking value %q", name, f)
		}
		if insertDataRE.MatchString(sql) {
			t.Errorf("file %s writes data rows", name)
		}
	}
}

// TestOtherModulesRefsHaveNoForeignKey: clients, appointments and
// appointment types belong to other modules and are named by value only.
func TestOtherModulesRefsHaveNoForeignKey(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, line := range strings.Split(mig.UpSQL, "\n") {
			for _, col := range []string{"client_ref", "appointment_ref", "appointment_type_id"} {
				if strings.Contains(line, col) && strings.Contains(line, "REFERENCES") {
					t.Errorf("version %d: %s", mig.Version, strings.TrimSpace(line))
				}
			}
		}
	}
}

func TestDownDropsUpTablesAndFunctions(t *testing.T) {
	fnRE := regexp.MustCompile(`CREATE OR REPLACE FUNCTION (\w+)\(\)`)
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			if !strings.Contains(mig.DownSQL, fmt.Sprintf("DROP TABLE %s;", table)) {
				t.Errorf("version %d down file does not drop %s", mig.Version, table)
			}
		}
		for _, m := range fnRE.FindAllStringSubmatch(mig.UpSQL, -1) {
			if !strings.Contains(mig.DownSQL, fmt.Sprintf("DROP FUNCTION %s();", m[1])) {
				t.Errorf("version %d down file does not drop function %s", mig.Version, m[1])
			}
		}
	}
}

// TestFunctionsAreInvokerAndPinned: trigger functions run with the caller's
// rights and a fixed search path, and are created with OR REPLACE because
// the test database reset drops tables, not functions.
func TestFunctionsAreInvokerAndPinned(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		n := strings.Count(sql, "CREATE OR REPLACE FUNCTION")
		if strings.Count(sql, "CREATE FUNCTION") != 0 {
			t.Errorf("file %s creates a function without OR REPLACE", name)
		}
		if strings.Count(sql, "SECURITY INVOKER SET search_path = public") != n {
			t.Errorf("file %s has a function that is not SECURITY INVOKER with a pinned search_path", name)
		}
		if strings.Contains(sql, "SECURITY DEFINER") {
			t.Errorf("file %s uses SECURITY DEFINER", name)
		}
	}
}

func TestMergesWithCoreMigrations(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core, estimates): %v", err)
	}
	migs, err := migrate.FromFS(merged)
	if err != nil {
		t.Fatalf("migrate.FromFS(merged): %v", err)
	}
	core, err := migrate.FromFS(coremigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) != len(core)+len(loadMigrations(t)) {
		t.Errorf("merged has %d migrations, want %d", len(migs), len(core)+len(loadMigrations(t)))
	}
	if last := core[len(core)-1].Version; last >= minVersion {
		t.Errorf("core version %d reaches into this module's range", last)
	}
}
