package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, LockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, LockKey)
		conn.Release()
	})
}

func syntheticSuffix(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate synthetic table suffix: %v", err)
	}
	return hex.EncodeToString(b[:])
}

func ownedPublicTables(ctx context.Context, t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind IN ('r', 'p')
		  AND pg_get_userbyid(c.relowner) = current_user
		ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("list owned public tables: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan owned public table: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list owned public tables: %v", err)
	}
	return names
}

func TestResetDropsEveryOwnedPublicTable(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)

	var database string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&database); err != nil {
		t.Fatalf("check current database: %v", err)
	}
	if database != DatabaseName {
		t.Skipf("NEWMILL_TEST_DB_DSN points at %s, not %s; skipping PostgreSQL integration test", database, DatabaseName)
	}

	suffix := syntheticSuffix(t)
	lowerName := "SYNTH_reset_" + suffix
	mixedName := "SYNTH_Reset_" + suffix
	for _, name := range []string{lowerName, mixedName} {
		statement := `CREATE TABLE ` + pgx.Identifier{name}.Sanitize() + ` (id integer)`
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("create stray synthetic table: %v", err)
		}
	}

	if err := Reset(ctx, pool); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	left := ownedPublicTables(ctx, t, pool)
	if len(left) != 0 {
		t.Errorf("owned public tables left after Reset: %v; want none", left)
	}

	if err := Reset(ctx, pool); err != nil {
		t.Fatalf("Reset on the empty schema: %v", err)
	}
}
