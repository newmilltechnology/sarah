//go:build !assembly

package seeddemo

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/construction/conforms"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
)

// The neutral and property seeds make a business and its two logins, all
// synthetic; the property company also has its property records.
func TestNeutralAndPropertySeedsOverPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	all, _ := allmigrations.FS()
	if err := migrate.Up(ctx, pool, all); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	key := make([]byte, 32)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for name, seed := range map[string]func(context.Context, *pgxpool.Pool, []byte) (string, string, error){
		"neutral":      Neutral,
		"construction": Construction,
		"swimschool":   SwimSchool,
		"property": func(ctx context.Context, pool *pgxpool.Pool, key []byte) (string, string, error) {
			return Property(ctx, pool, key, now)
		},
	} {
		id, text, err := seed(ctx, pool, key)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.HasPrefix(text, "SYNTHETIC ") || !strings.Contains(text, "clinic: "+id) {
			t.Errorf("%s: credentials text does not name the synthetic business", name)
		}
		var staff, real int
		var covered bool
		var tenantName string
		if err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT name, hipaa_covered FROM tenants WHERE id = $1`, id).Scan(&tenantName, &covered); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT synthetic) FROM users WHERE tenant_id = $1`, id).Scan(&staff, &real); err != nil {
				return err
			}
			return nil
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantStaff := 2
		if name == "construction" {
			wantStaff = 3
		}
		if staff != wantStaff || real != 0 || covered || !strings.HasPrefix(tenantName, "SYNTH") {
			t.Errorf("%s: %q covered %v, %d staff (%d not synthetic)", name, tenantName, covered, staff, real)
		}
		if name == "construction" {
			var templates int
			if err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT count(*) FROM forms_templates WHERE tenant_id = $1`, id).Scan(&templates)
			}); err != nil || templates != len(conforms.Samples()) {
				t.Errorf("construction sample forms = %d, %v", templates, err)
			}
		}
		if name == "swimschool" {
			var levels, skills int
			if err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM swim_levels WHERE tenant_id = $1 AND synthetic AND active),
					(SELECT count(*) FROM swim_skills WHERE tenant_id = $1 AND synthetic AND active)`, id).Scan(&levels, &skills)
			}); err != nil || levels != len(swimProgramme) || skills != 16 {
				t.Errorf("swim school programme: %d levels, %d skills, %v", levels, skills, err)
			}
		}
		if name == "property" {
			if p, u, r, a := propertyCounts(ctx, t, pool, id); p != 1 || u != 2 || r != 1 || a != 1 {
				t.Errorf("property seed: %d properties, %d units, %d residents, %d active leases", p, u, r, a)
			}
		}
	}
}

// The property seed's records went through the property service: one
// property, two units, one resident and an active lease, all synthetic.
func propertyCounts(ctx context.Context, t *testing.T, pool *pgxpool.Pool, id string) (props, units, residents, active int) {
	t.Helper()
	if err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
		for q, dst := range map[string]*int{
			`SELECT count(*) FROM properties WHERE tenant_id = $1 AND synthetic`:     &props,
			`SELECT count(*) FROM property_units WHERE tenant_id = $1 AND synthetic`: &units,
			// A resident is a customer record, and the property keeps its own row.
			`SELECT count(*) FROM property_residents r JOIN clients c ON c.id = r.id AND c.tenant_id = r.tenant_id WHERE r.tenant_id = $1 AND r.synthetic AND c.synthetic`: &residents,
			`SELECT count(*) FROM property_leases WHERE tenant_id = $1 AND synthetic AND status = 'active'`:                                                                &active,
		} {
			if err := tx.QueryRow(ctx, q, id).Scan(dst); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("property counts: %v", err)
	}
	return
}
