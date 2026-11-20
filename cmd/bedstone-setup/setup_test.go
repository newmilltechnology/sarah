package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/backup"
	"newmill-platform/internal/config"
	"newmill-platform/internal/modules/clientrecord/notes/notespg"
	"newmill-platform/internal/tenancy"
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
	env := envText("a", "o", make([]byte, 32), "c", `C:\x`, make([]byte, 32), `C:\pg\bin`, `C:\data`, "b", "")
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

// TestBackupAndRestoreOnANewMachine installs a clinic, copies it, installs
// a second, separate one (a "new machine": its own cluster, keys and
// synthetic clinic), restores the copy there with the first one's recovery
// sheet, and reads the first clinic's sealed notes back on the second.
func TestBackupAndRestoreOnANewMachine(t *testing.T) {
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
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) }
	mk := func(port int) *setup {
		s := &setup{pgDir: pg, dataDir: t.TempDir(), port: port, run: execRunner{}, out: &bytes.Buffer{}, now: now}
		t.Cleanup(func() { _ = s.uninstall() })
		if err := s.install(ctx); err != nil {
			t.Fatalf("install on %d: %v", port, err)
		}
		return s
	}
	a, b := mk(54393), mk(54394)
	envA, _ := config.Load(a.envPath())
	key, _ := base64.StdEncoding.DecodeString(envA[EnvBackupKey])
	copyPath, err := backup.Run(ctx, backup.Config{PgBin: a.bin(""), OwnerDSN: envA[EnvBackupDSN], Dir: t.TempDir(), Key: key}, now())
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if err := b.restore(ctx, copyPath, filepath.Join(a.adminDir(), recoveryFile)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	envB, _ := config.Load(b.envPath())
	if envB[EnvClinicID] != envA[EnvClinicID] || envB[config.EnvFieldKey] != envA[config.EnvFieldKey] {
		t.Fatal("the new machine did not take the restored clinic and its field key")
	}
	if envB[config.EnvDBDSN] == envA[config.EnvDBDSN] {
		t.Fatal("the new machine's own database login was replaced")
	}
	fieldKey, _ := base64.StdEncoding.DecodeString(envB[config.EnvFieldKey])
	pool, err := pgxpool.New(ctx, envB[config.EnvDBDSN])
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var clients []string
	if err := tenancy.WithTenant(ctx, pool, envB[EnvClinicID], func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT client_id::text FROM client_notes`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			clients = append(clients, id)
		}
		return rows.Err()
	}); err != nil || len(clients) == 0 {
		t.Fatalf("restored notes = %v, %v", clients, err)
	}
	store, _ := notespg.New(pool, fieldKey)
	list, err := store.ListForClient(ctx, envB[EnvClinicID], clients[0])
	if err != nil || len(list) == 0 || !strings.Contains(list[0].Body, "SYNTH") {
		t.Fatalf("the first clinic's notes did not open on the new machine: %v", err)
	}
	events, _ := pgstore.New(pool).All(ctx, envB[EnvClinicID])
	if ok, bad := audit.Verify(events); !ok || events[len(events)-1].Action != "backup.restore" {
		t.Fatalf("chain after restore: ok=%v bad=%d last=%s", ok, bad, events[len(events)-1].Action)
	}
}

// initdb runs without administrator rights, so its password file must not
// be in the administrators-only folder (the first install on Frigg failed
// there).
func TestInitdbPasswordFileIsOutsideTheAdminFolder(t *testing.T) {
	pg := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pg, "bin"), 0o755)
	for _, f := range []string{"initdb.exe", "pg_ctl.exe", "postgres.exe"} {
		_ = os.WriteFile(filepath.Join(pg, "bin", f), nil, 0o755)
	}
	r := &recordRunner{fail: map[string]bool{"initdb": true}}
	s := &setup{pgDir: pg, dataDir: t.TempDir(), service: true, port: 54329, run: r, out: &bytes.Buffer{}}
	_ = s.install(context.Background())
	for _, c := range r.calls {
		if strings.HasPrefix(c, "initdb") {
			if strings.Contains(c, s.adminDir()) || !strings.Contains(c, "--pwfile=") {
				t.Fatalf("initdb call = %s", c)
			}
			return
		}
	}
	t.Fatal("initdb was not called")
}

// The service's own account exists only once the service does, so the
// service is created before the backup folder's rights name it (the second
// install on Frigg failed there).
func TestServerServiceIsCreatedBeforeItsAccountIsNamed(t *testing.T) {
	r := &recordRunner{fail: map[string]bool{"sc.exe query": true}}
	s := &setup{dataDir: t.TempDir(), service: true, serverExe: `C:\Program Files\Bedstone\bedstone-server.exe`, run: r, out: &bytes.Buffer{},
		now: time.Now}
	_ = os.MkdirAll(s.adminDir(), 0o700)
	if err := s.createServerService(); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverySheet("SYNTH", make([]byte, 32), make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	created, named := -1, -1
	for i, c := range r.calls {
		if strings.HasPrefix(c, "sc.exe create BedstoneServer") && created < 0 {
			created = i
		}
		if strings.Contains(c, serverAccount) && strings.HasPrefix(c, "icacls") && named < 0 {
			named = i
		}
	}
	if created < 0 || named < 0 || created > named {
		t.Fatalf("created at %d, account named at %d:\n%s", created, named, strings.Join(r.calls, "\n"))
	}
}

// An install that stopped part way (no configuration written) is finished
// by running the installer again: the synthetic database it left is
// rebuilt from empty under fresh keys.
func TestRerunAfterAnUnfinishedInstall(t *testing.T) {
	pg := os.Getenv("NEWMILL_TEST_PG_DIR")
	if pg == "" {
		pg = `C:\Program Files\PostgreSQL\18`
	}
	if _, err := os.Stat(filepath.Join(pg, "bin", "initdb.exe")); err != nil || testing.Short() {
		t.Skip("PostgreSQL binaries not found, or short mode")
	}
	var out bytes.Buffer
	s := &setup{pgDir: pg, dataDir: t.TempDir(), port: 54395, run: execRunner{}, out: &out, now: time.Now}
	t.Cleanup(func() { _ = s.uninstall() })
	ctx := context.Background()
	if err := s.install(ctx); err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := os.Remove(s.envPath()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := s.install(ctx); err != nil {
		t.Fatalf("rerun: %v (%s)", err, out.String())
	}
	if !strings.Contains(out.String(), "unfinished database cleared") || !strings.Contains(out.String(), "installed") {
		t.Fatalf("rerun steps = %s", out.String())
	}
}
