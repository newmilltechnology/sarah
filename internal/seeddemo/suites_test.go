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
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/conflicts"
	"newmill-platform/internal/modules/credentials"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/deadlines"
	"newmill-platform/internal/modules/druglog"
	"newmill-platform/internal/modules/equipment"
	"newmill-platform/internal/modules/exercises"
	"newmill-platform/internal/modules/injectables"
	"newmill-platform/internal/modules/inspections"
	"newmill-platform/internal/modules/kennels"
	"newmill-platform/internal/modules/parts"
	"newmill-platform/internal/modules/vehicles"
	"newmill-platform/internal/modules/volunteers"
	"newmill-platform/internal/modules/workouts"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
)

// suiteSeed is one suite's seed as the test runs it, with what it must
// have made.
type suiteSeed struct {
	name  string
	seed  func(context.Context, *pgxpool.Pool, []byte, time.Time) (string, string, error)
	hipaa bool
	staff int
	specs []recordkit.Spec
	// views are the reports that must show at least one row, by
	// "<module>.<view>".
	views []string
}

func suiteSeeds() []suiteSeed {
	return []suiteSeed{
		{"allied", Allied, true, 3, []recordkit.Spec{exercises.Spec()}, []string{"exercises.reviews"}},
		{"medspa", MedSpa, true, 3, []recordkit.Spec{injectables.Spec()},
			[]string{"injectables.expiring", "injectables.stock", "injectables.recall"}},
		{"homecare", HomeCare, true, 3, []recordkit.Spec{credentials.Spec()}, []string{"credentials.expiring", "credentials.register"}},
		{"vet", Vet, false, 3, []recordkit.Spec{kennels.Spec(), druglog.Spec()},
			[]string{"kennels.today", "kennels.arrivals", "druglog.balances", "druglog.log", "druglog.witnessed"}},
		{"accounting", Accounting, false, 2, []recordkit.Spec{deadlines.Spec()}, []string{"deadlines.upcoming", "deadlines.overdue"}},
		{"law", Law, false, 2, []recordkit.Spec{deadlines.Spec(), conflicts.Spec()},
			[]string{"deadlines.upcoming", "deadlines.overdue", "conflicts.matches"}},
		{"trades", Trades, false, 3, []recordkit.Spec{equipment.Spec()}, []string{"equipment.due", "equipment.warranty"}},
		{"petcare", PetCare, false, 3, []recordkit.Spec{kennels.Spec()}, []string{"kennels.today", "kennels.arrivals"}},
		{"fitness", Fitness, false, 2, []recordkit.Spec{workouts.Spec()}, []string{"workouts.reassess", "workouts.attendance"}},
		{"autorepair", AutoRepair, false, 3, []recordkit.Spec{vehicles.Spec(), inspections.Spec(), parts.Spec()},
			[]string{"vehicles.due", "inspections.followup", "inspections.open", "parts.low", "parts.value"}},
		{"nonprofit", Nonprofit, false, 2, []recordkit.Spec{volunteers.Spec()}, []string{"volunteers.gaps", "volunteers.hours"}},
	}
}

// Each suite's seed makes a synthetic business with its logins, synthetic
// customers and synthetic records in each of its record modules, through
// the modules' own rules, and its reports have something to show.
func TestSuiteSeedsOverPostgres(t *testing.T) {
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
	store, err := custpg.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	clients, err := custsvc.New(store, pgpolicy.New(pool), audit.NewWriter(pgstore.New(pool)))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range suiteSeeds() {
		id, text, err := s.seed(ctx, pool, key, now)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if !strings.HasPrefix(text, "SYNTHETIC ") || !strings.Contains(text, "clinic: "+id) {
			t.Errorf("%s: credentials text does not name the synthetic business", s.name)
		}
		var staff, realStaff, custs, realCusts int
		var covered bool
		var tenantName, adminID string
		records := map[string][2]int{}
		if err := tenancy.WithTenant(ctx, pool, id, func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT name, hipaa_covered FROM tenants WHERE id = $1`, id).Scan(&tenantName, &covered); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT synthetic) FROM users WHERE tenant_id = $1`, id).Scan(&staff, &realStaff); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND role = 'admin'`, id).Scan(&adminID); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT synthetic) FROM clients WHERE tenant_id = $1`, id).Scan(&custs, &realCusts); err != nil {
				return err
			}
			for _, spec := range s.specs {
				var n, notSynth int
				if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT synthetic) FROM `+recordkit.TableName(spec.Module)+
					` WHERE tenant_id = $1`, id).Scan(&n, &notSynth); err != nil {
					return err
				}
				records[spec.Module] = [2]int{n, notSynth}
			}
			return nil
		}); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if staff != s.staff || realStaff != 0 || covered != s.hipaa || !strings.HasPrefix(tenantName, "SYNTH") {
			t.Errorf("%s: %q covered %v, %d staff (%d not synthetic)", s.name, tenantName, covered, staff, realStaff)
		}
		if custs == 0 || realCusts != 0 {
			t.Errorf("%s: %d customers, %d not synthetic", s.name, custs, realCusts)
		}
		for mod, n := range records {
			if n[0] == 0 || n[1] != 0 {
				t.Errorf("%s: %s has %d records, %d not synthetic", s.name, mod, n[0], n[1])
			}
		}

		// The reports the demo is for have rows.
		k, err := newKit(pool, key, clients, now, s.specs...)
		if err != nil {
			t.Fatal(err)
		}
		admin := authz.Actor{TenantID: id, UserID: adminID, Role: authz.RoleAdmin, MFAVerified: true}
		for _, v := range s.views {
			mod, view, _ := strings.Cut(v, ".")
			tab, err := k.svcs[mod].Report(ctx, admin, view)
			if err != nil || len(tab.Rows) == 0 {
				t.Errorf("%s: report %s: %d rows, %v", s.name, v, len(tab.Rows), err)
			}
		}
	}
}
