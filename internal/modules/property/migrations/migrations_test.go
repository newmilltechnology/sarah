package migrations

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"newmill-platform/internal/migrate"
	coremigrations "newmill-platform/server/migrations"
)

// This module owns versions 10001-10999.
const (
	minVersion = int64(10001)
	maxVersion = int64(10999)
)

var (
	createTableRE = regexp.MustCompile(`(?i)\bCREATE TABLE (\w+)`)
	grantRE       = regexp.MustCompile(`(?is)\bGRANT\s+(.+?)\s+ON\s+(\w+)\s+TO\s+newmill_app;`)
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
	want := []string{"properties_units", "residents", "leases", "rent_ledger", "maintenance", "documents", "vendors", "request_flow", "vendor_members", "request_media", "lease_end", "deposit_statement", "document_uploads", "residents_on_customers"}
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
			grants[g[2]] = strings.ToUpper(g[1])
		}
		for _, m := range createTableRE.FindAllStringSubmatch(sql, -1) {
			tbl := m[1]
			tables++
			for _, want := range []string{
				"ALTER TABLE " + tbl + " ENABLE ROW LEVEL SECURITY;",
				"ALTER TABLE " + tbl + " FORCE ROW LEVEL SECURITY;",
				"CREATE POLICY tenant_isolation ON " + tbl + " FOR ALL",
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
	if tables != 15 {
		t.Errorf("%d tables, want 15", tables)
	}
}

// The append-only tables are granted SELECT and INSERT only.
func TestAppendOnlyTables(t *testing.T) {
	all := strings.Join(func() []string {
		var out []string
		for _, s := range sqlFiles(t) {
			out = append(out, s)
		}
		return out
	}(), "\n")
	for _, tbl := range []string{"property_lease_residents", "property_payment_refunds", "property_documents", "property_deposit_settlements"} {
		if !strings.Contains(all, "GRANT SELECT, INSERT ON "+tbl+" TO newmill_app;") {
			t.Errorf("%s is not append-only", tbl)
		}
	}
}

// No column could hold card data, and documents are stored sealed only.
func TestNoCardColumnsAndSealedDocuments(t *testing.T) {
	for name, sql := range sqlFiles(t) {
		low := strings.ToLower(sql)
		for _, bad := range []string{"card_number", " pan ", "cvv", "cvc", "expiry", "security_code"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s holds %q", name, bad)
			}
		}
		if strings.Contains(low, "content bytea") {
			t.Errorf("%s stores document content unsealed", name)
		}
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
	if last := migs[len(migs)-1]; last.Version != 10014 {
		t.Errorf("last merged version %d", last.Version)
	}
}
