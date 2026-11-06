package migrate

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/testdb"
	"newmill-platform/server/migrations"
)

var _ Pool = (*pgxpool.Pool)(nil)

var appTables = []string{"tenants", "users", "care_team", "sessions", "audit_log"}

var tenantTables = []string{"users", "care_team", "sessions", "audit_log"}

const advisoryLockKey = "newmill-platform integration tests"

func testPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	return pool
}

func lockTestDB(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection for test lock: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, advisoryLockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, advisoryLockKey)
		conn.Release()
	})
}

func requireRoles(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ownerOK, appOK bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`,
	).Scan(&ownerOK, &appOK)
	if err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
}

func dropAll(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
}

func newTestUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hexDigits[v>>4], hexDigits[v&0x0f])
	}
	return string(out)
}

func TestMigrationsUpDownCleanly(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	migs, err := FromFS(migrations.FS)
	if err != nil {
		t.Fatalf("FromFS: %v", err)
	}

	if err := Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("Up: %v", err)
	}

	var applied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if applied != len(migs) {
		t.Fatalf("schema_migrations has %d rows, want %d", applied, len(migs))
	}

	present := tableNames(ctx, t, pool, appTables)
	for _, table := range appTables {
		if !present[table] {
			t.Errorf("table %s was not created by Up", table)
		}
	}

	locked := tableNames(ctx, t, pool, tenantTables)
	if len(locked) != len(tenantTables) {
		t.Errorf("row level security enabled and forced on %v, want %v", locked, tenantTables)
	}

	for _, row := range policies(ctx, t, pool, tenantTables) {
		if row.policy != "tenant_isolation" {
			t.Errorf("policy on %s is %q, want tenant_isolation", row.table, row.policy)
		}
		if !strings.Contains(row.using, "app.tenant_id") || !strings.Contains(row.check, "app.tenant_id") {
			t.Errorf("policy on %s does not filter on app.tenant_id (using=%q check=%q)", row.table, row.using, row.check)
		}
	}

	grants := tableGrants(ctx, t, pool, appTables)
	want := map[string][]string{
		"tenants":   {"SELECT", "INSERT", "UPDATE"},
		"users":     {"SELECT", "INSERT", "UPDATE"},
		"care_team": {"SELECT", "INSERT", "UPDATE"},
		"sessions":  {"SELECT", "INSERT", "UPDATE"},
		"audit_log": {"SELECT", "INSERT"},
	}
	for table, privileges := range want {
		got := grants[table]
		if len(got) != len(privileges) {
			t.Errorf("newmill_app privileges on %s are %v, want %v", table, got, privileges)
			continue
		}
		for _, privilege := range privileges {
			if !got[privilege] {
				t.Errorf("newmill_app is missing %s on %s", privilege, table)
			}
		}
	}

	var hasUsage bool
	if err := pool.QueryRow(ctx, `SELECT has_sequence_privilege('newmill_app', 'audit_log_id_seq', 'USAGE')`).Scan(&hasUsage); err != nil {
		t.Fatalf("check sequence privilege: %v", err)
	}
	if !hasUsage {
		t.Error("newmill_app lacks USAGE on audit_log_id_seq")
	}
	for _, privilege := range []string{"UPDATE", "DELETE"} {
		var allowed bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('newmill_app', 'audit_log', $1)`, privilege).Scan(&allowed); err != nil {
			t.Fatalf("check %s privilege: %v", privilege, err)
		}
		if allowed {
			t.Errorf("newmill_app holds %s on audit_log", privilege)
		}
	}

	rolledBack := 0
	for {
		applied, err := Down(ctx, pool, migrations.FS)
		if err != nil {
			t.Fatalf("Down: %v", err)
		}
		if !applied {
			break
		}
		rolledBack++
	}
	if rolledBack != len(migs) {
		t.Errorf("rolled back %d migrations, want %d", rolledBack, len(migs))
	}

	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&remaining); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if remaining != 0 {
		t.Errorf("schema_migrations has %d rows after rolling back everything, want 0", remaining)
	}
	left := tableNames(ctx, t, pool, appTables)
	if len(left) != 0 {
		t.Errorf("tables %v still exist after rolling back everything, want none", left)
	}
}

type policyRow struct {
	table  string
	policy string
	using  string
	check  string
}

func tableNames(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tables []string) map[string]bool {
	t.Helper()
	rows, err := pool.Query(ctx,
		`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_name = ANY($1)`, tables)
	if err != nil {
		t.Fatalf("query tables: %v", err)
	}
	defer rows.Close()
	found := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		found[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	return found
}

func policies(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tables []string) []policyRow {
	t.Helper()
	rows, err := pool.Query(ctx,
		`SELECT tablename, policyname, coalesce(qual, ''), coalesce(with_check, '') FROM pg_policies WHERE schemaname = 'public' AND tablename = ANY($1)`,
		tables)
	if err != nil {
		t.Fatalf("query policies: %v", err)
	}
	defer rows.Close()
	var found []policyRow
	for rows.Next() {
		var row policyRow
		if err := rows.Scan(&row.table, &row.policy, &row.using, &row.check); err != nil {
			t.Fatalf("scan policy: %v", err)
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list policies: %v", err)
	}
	if len(found) != len(tables) {
		t.Errorf("found %d tenant isolation policies, want %d", len(found), len(tables))
	}
	return found
}

func tableGrants(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tables []string) map[string]map[string]bool {
	t.Helper()
	rows, err := pool.Query(ctx,
		`SELECT table_name, privilege_type FROM information_schema.role_table_grants WHERE grantee = 'newmill_app' AND table_schema = 'public' AND table_name = ANY($1)`,
		tables)
	if err != nil {
		t.Fatalf("query grants: %v", err)
	}
	defer rows.Close()
	grants := make(map[string]map[string]bool)
	for rows.Next() {
		var table, privilege string
		if err := rows.Scan(&table, &privilege); err != nil {
			t.Fatalf("scan grant: %v", err)
		}
		if grants[table] == nil {
			grants[table] = make(map[string]bool)
		}
		grants[table][privilege] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list grants: %v", err)
	}
	return grants
}

func TestNewmillAppCannotUpdateOrDeleteAuditLog(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	dropAll(ctx, t, pool)
	t.Cleanup(func() { dropAll(ctx, t, pool) })

	if err := Up(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("Up: %v", err)
	}

	tenant := newTestUUID(t)
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
		tenant, "SYNTH-tenant-audit-test"); err != nil {
		t.Fatalf("insert synthetic tenant: %v", err)
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	t.Cleanup(conn.Release)

	if _, err := conn.Exec(ctx, `SET ROLE newmill_app`); err != nil {
		t.Skipf("cannot assume role newmill_app: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`)
	})

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		t.Fatalf("set app.tenant_id: %v", err)
	}

	var digest [32]byte
	if _, err := rand.Read(digest[:]); err != nil {
		t.Fatalf("generate audit hash: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO audit_log (tenant_id, actor_user_id, action, object_type, object_id, outcome, source, prev_hash, hash)
		 VALUES ($1, NULL, $2, $3, $4, $5, $6, NULL, $7)`,
		tenant, "SYNTH-audit-insert", "SYNTH-object", "SYNTH-object-000001", "success", "SYNTH-integration-test", digest[:]); err != nil {
		t.Fatalf("insert into audit_log as newmill_app: %v", err)
	}

	var seen int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&seen); err != nil {
		t.Fatalf("select from audit_log as newmill_app: %v", err)
	}
	if seen != 1 {
		t.Errorf("newmill_app sees %d audit_log rows, want 1", seen)
	}

	// A refused statement aborts the transaction, so each one runs inside
	// a savepoint that is rolled back before the next statement.
	updateSP, err := tx.Begin(ctx)
	if err != nil {
		t.Fatalf("savepoint before UPDATE: %v", err)
	}
	if _, err := updateSP.Exec(ctx, `UPDATE audit_log SET action = 'SYNTH-tampered'`); err == nil {
		t.Error("newmill_app was able to UPDATE audit_log")
	} else {
		wantInsufficientPrivilege(t, err, "UPDATE")
	}
	if err := updateSP.Rollback(ctx); err != nil {
		t.Fatalf("roll back savepoint after UPDATE: %v", err)
	}

	// A refused statement aborts the transaction, so each one runs inside
	// a savepoint that is rolled back before the next statement.
	deleteSP, err := tx.Begin(ctx)
	if err != nil {
		t.Fatalf("savepoint before DELETE: %v", err)
	}
	if _, err := deleteSP.Exec(ctx, `DELETE FROM audit_log`); err == nil {
		t.Error("newmill_app was able to DELETE from audit_log")
	} else {
		wantInsufficientPrivilege(t, err, "DELETE")
	}
	if err := deleteSP.Rollback(ctx); err != nil {
		t.Fatalf("roll back savepoint after DELETE: %v", err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit audit insert: %v", err)
	}

	// Row level security is forced on audit_log, so the count runs with the
	// tenant set, inside a read-only transaction of its own.
	var persisted int
	countTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin count transaction: %v", err)
	}
	defer countTx.Rollback(ctx)
	if _, err := countTx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		t.Fatalf("set app.tenant_id for count: %v", err)
	}
	if err := countTx.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'SYNTH-audit-insert'`).Scan(&persisted); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	if persisted != 1 {
		t.Errorf("audit insert persisted %d rows, want 1", persisted)
	}
}

func wantInsufficientPrivilege(t *testing.T, err error, operation string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Errorf("%s on audit_log: got %v, want a PostgreSQL error", operation, err)
		return
	}
	if pgErr.Code != "42501" {
		t.Errorf("%s on audit_log: got SQLSTATE %s, want 42501 (insufficient_privilege)", operation, pgErr.Code)
	}
}
