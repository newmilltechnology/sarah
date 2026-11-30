//go:build !assembly

package seeddemo

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
)

// The neutral and property seeds make a business and its two logins, all
// synthetic, and nothing a module owns.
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
	for name, seed := range map[string]func(context.Context, *pgxpool.Pool, []byte) (string, string, error){
		"neutral": Neutral, "property": Property,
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
		if staff != 2 || real != 0 || covered || !strings.HasPrefix(tenantName, "SYNTH") {
			t.Errorf("%s: %q covered %v, %d staff (%d not synthetic)", name, tenantName, covered, staff, real)
		}
	}
}
