package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/config"
)

type recordRunner struct {
	calls []string
	fail  map[string]bool
}

func (r *recordRunner) Run(name string, args ...string) error {
	line := filepath.Base(name) + " " + strings.Join(args, " ")
	r.calls = append(r.calls, line)
	for k := range r.fail {
		if strings.HasPrefix(line, k) {
			return errors.New("fake failure")
		}
	}
	return nil
}

func TestTextsAndDSN(t *testing.T) {
	if got := dsn("r", "p", "d", 54329); got != "postgres://r:p@127.0.0.1:54329/d?sslmode=disable" {
		t.Fatalf("dsn = %q", got)
	}
	conf := confText(54329)
	if !strings.Contains(conf, "listen_addresses = '127.0.0.1'") || !strings.Contains(conf, "port = 54329") {
		t.Fatalf("conf = %q", conf)
	}
	env := envText("a", "o", make([]byte, 32), "c", `C:\x`)
	for _, k := range []string{"NEWMILL_DB_DSN=a", "NEWMILL_OWNER_DB_DSN=o", "NEWMILL_FIELD_KEY=", "NEWMILL_CLINIC_ID=c", `NEWMILL_CERTS=C:\x`} {
		if !strings.Contains(env, k) {
			t.Errorf("env lacks %q", k)
		}
	}
}

func TestInstallRefusesWithoutBundledPostgres(t *testing.T) {
	s := &setup{pgDir: t.TempDir(), dataDir: t.TempDir(), run: &recordRunner{}, out: &bytes.Buffer{}}
	if err := s.install(context.Background()); err == nil || !strings.Contains(err.Error(), "bundled PostgreSQL") {
		t.Fatalf("install without PostgreSQL = %v", err)
	}
}

func TestServiceStepsUseSIDsAndNoSecrets(t *testing.T) {
	pg := t.TempDir()
	for _, f := range []string{"initdb.exe", "pg_ctl.exe", "postgres.exe"} {
		_ = os.MkdirAll(filepath.Join(pg, "bin"), 0o755)
		_ = os.WriteFile(filepath.Join(pg, "bin", f), nil, 0o755)
	}
	r := &recordRunner{fail: map[string]bool{"initdb": true}}
	s := &setup{pgDir: pg, dataDir: t.TempDir(), service: true, port: 54329, run: r, out: &bytes.Buffer{}}
	if err := s.install(context.Background()); err == nil || err.Error() != "initdb" {
		t.Fatalf("install with a failing initdb = %v", err)
	}
	joined := strings.Join(r.calls, "\n")
	if !strings.Contains(joined, "icacls") || !strings.Contains(joined, sidAdministrators) {
		t.Fatalf("calls = %s", joined)
	}
	if strings.Contains(joined, "PASSWORD") {
		t.Fatal("a password reached a command line")
	}
	if _, err := os.Stat(filepath.Join(s.adminDir(), "initdb-pw.tmp")); !os.IsNotExist(err) {
		t.Fatal("the initdb password file was left behind")
	}
}

// TestInstallUpgradeUninstallWithRealPostgres runs the whole install
// against the PostgreSQL binaries on this machine, without a Windows
// service: a private cluster in a temp folder, then the upgrade path, then
// the stop. It skips where those binaries are not found.
func TestInstallUpgradeUninstallWithRealPostgres(t *testing.T) {
	pg := os.Getenv("NEWMILL_TEST_PG_DIR")
	if pg == "" {
		pg = `C:\Program Files\PostgreSQL\18`
	}
	if _, err := os.Stat(filepath.Join(pg, "bin", "initdb.exe")); err != nil {
		t.Skip("PostgreSQL binaries not found; set NEWMILL_TEST_PG_DIR")
	}
	if testing.Short() {
		t.Skip("short mode")
	}
	data := t.TempDir()
	var out bytes.Buffer
	s := &setup{pgDir: pg, dataDir: data, service: false, port: 54391, run: execRunner{}, out: &out,
		now: func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) }}
	t.Cleanup(func() { _ = s.uninstall() })
	ctx := context.Background()
	if err := s.install(ctx); err != nil {
		t.Fatalf("install: %v (steps: %s)", err, out.String())
	}
	env, err := config.Load(filepath.Join(data, envFile))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, env[config.EnvDBDSN])
	if err != nil {
		t.Fatalf("connect as the app: %v", err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE tablename IN ('clients', 'client_notes', 'user_keys', 'audit_outbox')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("tables = %d, %v", n, err)
	}
	conn.Close(ctx)
	logins, err := os.ReadFile(filepath.Join(data, loginsFile))
	if err != nil || !strings.Contains(string(logins), "clinic: "+env[EnvClinicID]) {
		t.Fatal("the synthetic logins file does not name the clinic")
	}
	if strings.Contains(out.String(), "postgres://") || strings.Contains(out.String(), env[config.EnvFieldKey]) {
		t.Fatal("setup printed a secret")
	}
	// A second run is an upgrade and keeps the configuration.
	before, _ := os.ReadFile(filepath.Join(data, envFile))
	out.Reset()
	if err := s.install(ctx); err != nil || !strings.Contains(out.String(), "upgraded") {
		t.Fatalf("second install = %v, %s", err, out.String())
	}
	after, _ := os.ReadFile(filepath.Join(data, envFile))
	if !bytes.Equal(before, after) {
		t.Fatal("an upgrade changed the configuration")
	}
}

func TestServerServiceLocksSecrets(t *testing.T) {
	r := &recordRunner{fail: map[string]bool{"sc.exe query": true}}
	s := &setup{dataDir: `C:\ProgramData\Bedstone`, service: true, serverExe: `C:\Program Files\Bedstone\bedstone-server.exe`, run: r, out: &bytes.Buffer{}}
	if err := s.serverService(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(r.calls, "\n")
	for _, want := range []string{"sc.exe create BedstoneServer binPath=", `obj= NT SERVICE\BedstoneServer`, "depend= BedstoneDB",
		`icacls C:\ProgramData\Bedstone\bedstone.env /inheritance:r`, `key.pem /inheritance:r`, `NT SERVICE\BedstoneServer:R`, "sc.exe start BedstoneServer"} {
		if !strings.Contains(joined, want) {
			t.Errorf("calls lack %q:\n%s", want, joined)
		}
	}
	none := &setup{service: true, run: &recordRunner{}, out: &bytes.Buffer{}}
	if err := none.serverService(); err != nil || len(none.run.(*recordRunner).calls) != 0 {
		t.Fatal("a setup without a server binary touched services")
	}
}
