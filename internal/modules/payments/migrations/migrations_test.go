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

// The version range this module owns: core 0001-0999, clientrecord 1001-1999,
// scheduling 2001-2999, notes 3001-3999, payments 4001-4999.
const (
	minVersion = int64(4001)
	maxVersion = int64(4999)
)

var (
	fileNameRE    = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+(\w+);`)
	quotedLitRE   = regexp.MustCompile(`'([^']*)'`)
	emailLitRE    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	phoneLitRE    = regexp.MustCompile(`\+?\d[\d\s().-]{6,}\d`)
	insertDataRE  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\b`)
	columnRE      = regexp.MustCompile(`(?m)^\s+([a-z_][a-z0-9_]*)\s+(uuid|text|bigint|boolean|timestamptz|integer|bytea|jsonb)\b`)
)

// wantGrants is every grant to newmill_app, by table. No DELETE anywhere: a
// mistake is voided or refunded, never erased. Refunds are append-only.
var wantGrants = map[string]string{
	"charges":         "SELECT, INSERT, UPDATE",
	"payments":        "SELECT, INSERT, UPDATE",
	"payment_refunds": "SELECT, INSERT",
}

// allowedLiterals are the only quoted literals the files may hold: the kind,
// method, status and currency values, the kind and period patterns, and the
// tenant policy's setting key.
var allowedLiterals = map[string]bool{
	"session_fee": true, "late_cancel_fee": true, "no_show_fee": true, "adjustment": true,
	"write_off": true, `^[a-z][a-z0-9_]{1,39}$`: true, `^2[01][0-9]{2}-(0[1-9]|1[0-2])$`: true,
	"card": true, "cash": true, "check": true,
	"pending": true, "succeeded": true, "failed": true, "refunded": true, "partly_refunded": true,
	"USD":           true,
	"app.tenant_id": true,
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
	for i, mig := range loadMigrations(t) {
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
	want := []string{"charges", "payment_refunds", "payments"}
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
		if f := phoneLitRE.FindString(sql); f != "" {
			t.Errorf("file %s holds a phone-looking value %q", name, f)
		}
		if insertDataRE.MatchString(sql) {
			t.Errorf("file %s writes data rows", name)
		}
	}
}

// TestNoColumnForCardData: no column may be named for a card number, expiry
// or security code, so card data has nowhere to live.
func TestNoColumnForCardData(t *testing.T) {
	banned := []string{"card", "pan", "cvc", "cvv", "expir", "number"}
	seen := 0
	for name, sql := range sqlFiles(t) {
		for _, m := range columnRE.FindAllStringSubmatch(sql, -1) {
			seen++
			for _, b := range banned {
				if strings.Contains(m[1], b) {
					t.Errorf("file %s has column %q, named for card data", name, m[1])
				}
			}
		}
	}
	if seen < 30 {
		t.Errorf("found only %d columns; the column pattern is not reading the files", seen)
	}
}

func TestClientAndBookingRefsHaveNoForeignKey(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, line := range strings.Split(mig.UpSQL, "\n") {
			if (strings.Contains(line, "customer_ref") || strings.Contains(line, "booking_ref")) &&
				strings.Contains(line, "REFERENCES") {
				t.Errorf("version %d: %s", mig.Version, strings.TrimSpace(line))
			}
		}
	}
}

func TestDownDropsUpTables(t *testing.T) {
	for _, mig := range loadMigrations(t) {
		for _, table := range createdTables(mig.UpSQL) {
			if !strings.Contains(mig.DownSQL, fmt.Sprintf("DROP TABLE %s;", table)) {
				t.Errorf("version %d down file does not drop %s", mig.Version, table)
			}
		}
	}
}

func TestMergesWithCoreMigrations(t *testing.T) {
	merged, err := migrate.Merge(coremigrations.FS, FS)
	if err != nil {
		t.Fatalf("migrate.Merge(core, payments): %v", err)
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
