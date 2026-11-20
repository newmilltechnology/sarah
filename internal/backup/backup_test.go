package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/testdb"
)

func key(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal("random key")
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := key(t)
	file, err := Seal(k, []byte("SYNTH dump"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(file, []byte(Magic)) || bytes.Contains(file, []byte("SYNTH dump")) {
		t.Fatal("a copy is not sealed")
	}
	if dump, err := Open(k, file); err != nil || string(dump) != "SYNTH dump" {
		t.Fatalf("Open = %q, %v", dump, err)
	}
	if _, err := Open(key(t), file); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("wrong key = %v", err)
	}
	if _, err := Open(k, []byte("not a backup")); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("other file = %v", err)
	}
	file[len(file)-1] ^= 1
	if _, err := Open(k, file); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("tampered copy = %v", err)
	}
}

func TestPgArgsKeepPasswordOffTheCommandLine(t *testing.T) {
	conn, pw, err := pgArgs("postgres://owner:SYNTHsecret@127.0.0.1:54329/bedstone?sslmode=disable")
	if err != nil || pw != "SYNTHsecret" || strings.Contains(conn, "SYNTHsecret") || !strings.Contains(conn, "owner@127.0.0.1:54329/bedstone") {
		t.Fatalf("pgArgs = %q, %v", conn, err)
	}
	if _, _, err := pgArgs("mysql://x"); err == nil {
		t.Fatal("a non-postgres DSN was accepted")
	}
}

func TestPruneKeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC)
	for i := 0; i < 20; i++ {
		_ = os.WriteFile(filepath.Join(dir, Name(base.AddDate(0, 0, i))), []byte("x"), 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, "SYNTH-other-file.txt"), []byte("x"), 0o600)
	if err := Prune(dir, Keep); err != nil {
		t.Fatal(err)
	}
	list, _ := List(dir)
	if len(list) != Keep || list[0] != Name(base.AddDate(0, 0, 19)) || list[Keep-1] != Name(base.AddDate(0, 0, 6)) {
		t.Fatalf("kept %v", list)
	}
	if _, err := os.Stat(filepath.Join(dir, "SYNTH-other-file.txt")); err != nil {
		t.Fatal("prune removed a file that is not a copy")
	}
	if got := Describe(list[0]); got != "2026-11-20 02:00 (UTC)" {
		t.Fatalf("Describe = %q", got)
	}
}

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("SYNTH", -6*3600)
	before := time.Date(2026, 11, 20, 1, 0, 0, 0, loc)
	if got := NextRun(before, 2, loc); !got.Equal(time.Date(2026, 11, 20, 2, 0, 0, 0, loc)) {
		t.Fatalf("NextRun before 2 = %v", got)
	}
	at := time.Date(2026, 11, 20, 2, 0, 0, 0, loc)
	if got := NextRun(at, 2, loc); !got.Equal(time.Date(2026, 11, 21, 2, 0, 0, 0, loc)) {
		t.Fatalf("NextRun at 2 = %v", got)
	}
}

func TestRunRefusesAnIncompleteConfig(t *testing.T) {
	if _, err := Run(context.Background(), Config{}, time.Now()); !errors.Is(err, ErrConfig) {
		t.Fatalf("Run = %v", err)
	}
	if err := Restore(context.Background(), Config{}, "x"); !errors.Is(err, ErrConfig) {
		t.Fatalf("Restore = %v", err)
	}
}

// TestBackupAndRestoreOverPostgres makes a copy of the test database,
// changes it, restores the copy and finds the change undone.
func TestBackupAndRestoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	bin := os.Getenv("NEWMILL_TEST_PG_DIR")
	if bin == "" {
		bin = `C:\Program Files\PostgreSQL\18`
	}
	bin = filepath.Join(bin, "bin")
	if _, err := os.Stat(filepath.Join(bin, "pg_dump.exe")); err != nil {
		t.Skip("pg_dump not found; set NEWMILL_TEST_PG_DIR")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed")
	}
	defer pool.Close()
	lock, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = lock.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
	}()
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset: %v", err)
	}
	defer func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) }()
	conn := pool
	if _, err := conn.Exec(ctx, `CREATE TABLE backup_probe (v text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO backup_probe VALUES ('SYNTH kept')`); err != nil {
		t.Fatal(err)
	}
	cfg := Config{PgBin: bin, OwnerDSN: dsn, Dir: t.TempDir(), Key: key(t)}
	path, err := Run(ctx, cfg, time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("SYNTH kept")) {
		t.Fatal("the copy holds the data in the clear")
	}
	if _, err := conn.Exec(ctx, `DELETE FROM backup_probe`); err != nil {
		t.Fatal(err)
	}
	wrong := cfg
	wrong.Key = key(t)
	if err := Restore(ctx, wrong, path); !errors.Is(err, ErrNotBackup) {
		t.Fatalf("restore under the wrong key = %v", err)
	}
	if err := Restore(ctx, cfg, path); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	var v string
	if err := conn.QueryRow(ctx, `SELECT v FROM backup_probe`).Scan(&v); err != nil || v != "SYNTH kept" {
		t.Fatalf("after restore = %q, %v", v, err)
	}
}
