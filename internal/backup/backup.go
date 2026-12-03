// Package backup makes and restores Bedstone's encrypted database copies
// (Nicky's pick, 2026-11-20): the whole database dumped with the bundled
// pg_dump (custom format), sealed with AES-256-GCM under the backup key
// (internal/fieldcrypt), written to the clinic's chosen folder, the newest
// 14 kept. A copy is useless without the backup key, which lives in the
// server's configuration and on the recovery sheet made at install.
//
// No password ever reaches a command line: pg_dump and pg_restore get it in
// their environment (PGPASSWORD), and the connection string they see has
// none. Nothing here logs record content.
package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"newmill-platform/internal/fieldcrypt"
)

// Magic starts every backup file and is bound into its seal, so a file of
// another kind never opens as a backup.
const Magic = "BEDSTONE-BACKUP-1\n"

// Keep is how many copies are kept.
const Keep = 14

// filePrefix and fileSuffix name a backup: bedstone-YYYYMMDD-HHMMSS.bsbk.
const (
	filePrefix = "bedstone-"
	fileSuffix = ".bsbk"
	stampForm  = "20060102-150405"
)

var (
	// ErrNotBackup is returned for a file that is not a Bedstone backup or
	// does not open under the key.
	ErrNotBackup = errors.New("backup: not a Bedstone backup, or the wrong key")
	// ErrConfig is returned for a missing tool, folder, key or connection.
	ErrConfig = errors.New("backup: incomplete configuration")
)

// Config says where the tools, the database and the copies are.
type Config struct {
	PgBin    string // folder holding pg_dump.exe and pg_restore.exe
	OwnerDSN string // Run: a role that reads past row security (newmill_backup); Restore: the superuser
	Dir      string // where copies go
	Key      []byte // 32-byte backup key
}

func (c Config) check() error {
	if c.PgBin == "" || c.OwnerDSN == "" || c.Dir == "" || len(c.Key) != 32 {
		return ErrConfig
	}
	return nil
}

// pgArgs splits a postgres:// connection string into a password-free
// connection string for the command line and the password for its
// environment.
func pgArgs(dsn string) (conn, password string, err error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", "", ErrConfig
	}
	if u.User != nil {
		password, _ = u.User.Password()
		u.User = url.User(u.User.Username())
	}
	return u.String(), password, nil
}

func tool(bin, name string) string {
	exe := filepath.Join(bin, name+exeSuffix)
	if _, err := os.Stat(exe); err == nil {
		return exe
	}
	return filepath.Join(bin, name)
}

// Seal turns a dump into backup file bytes.
func Seal(key, dump []byte) ([]byte, error) {
	sealed, err := fieldcrypt.Seal(key, dump, []byte(Magic))
	if err != nil {
		return nil, err
	}
	return append([]byte(Magic), sealed...), nil
}

// Open turns backup file bytes back into the dump.
func Open(key, file []byte) ([]byte, error) {
	if !bytes.HasPrefix(file, []byte(Magic)) {
		return nil, ErrNotBackup
	}
	dump, err := fieldcrypt.Open(key, file[len(Magic):], []byte(Magic))
	if err != nil {
		return nil, ErrNotBackup
	}
	return dump, nil
}

// Name is the file name of a copy made at t.
func Name(t time.Time) string { return filePrefix + t.UTC().Format(stampForm) + fileSuffix }

// Run dumps the database, seals it, writes it to cfg.Dir and prunes to
// Keep copies. It returns the new file's path.
func Run(ctx context.Context, cfg Config, now time.Time) (string, error) {
	if err := cfg.check(); err != nil {
		return "", err
	}
	conn, pw, err := pgArgs(cfg.OwnerDSN)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return "", errors.New("backup: create the backup folder")
	}
	var dump, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, tool(cfg.PgBin, "pg_dump"), "-Fc", "-w", "--dbname="+conn)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
	cmd.Stdout, cmd.Stderr = &dump, &stderr
	if err := cmd.Run(); err != nil {
		return "", errors.New("backup: pg_dump failed")
	}
	file, err := Seal(cfg.Key, dump.Bytes())
	if err != nil {
		return "", errors.New("backup: seal")
	}
	path := filepath.Join(cfg.Dir, Name(now))
	tmp := path + ".partial"
	if err := os.WriteFile(tmp, file, 0o600); err != nil {
		return "", errors.New("backup: write the copy")
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", errors.New("backup: write the copy")
	}
	if err := Prune(cfg.Dir, Keep); err != nil {
		return path, err
	}
	return path, nil
}

// List returns the copies in dir, newest first.
func List(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasPrefix(n, filePrefix) && strings.HasSuffix(n, fileSuffix) {
			out = append(out, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// Prune removes all but the newest keep copies in dir. Only files named as
// copies are touched.
func Prune(dir string, keep int) error {
	list, err := List(dir)
	if err != nil {
		return errors.New("backup: list copies")
	}
	for i := keep; i < len(list); i++ {
		if err := os.Remove(filepath.Join(dir, list[i])); err != nil {
			return errors.New("backup: remove an old copy")
		}
	}
	return nil
}

// Restore opens a copy and restores it over the database cfg.OwnerDSN names,
// in one transaction: on any error the database is left as it was. It runs
// as a role that may set owners and write past row security: the
// superuser.
func Restore(ctx context.Context, cfg Config, path string) error {
	if err := cfg.check(); err != nil {
		return err
	}
	file, err := os.ReadFile(path)
	if err != nil {
		return errors.New("backup: read the copy")
	}
	dump, err := Open(cfg.Key, file)
	if err != nil {
		return err
	}
	conn, pw, err := pgArgs(cfg.OwnerDSN)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, tool(cfg.PgBin, "pg_restore"), "--clean", "--if-exists",
		"--single-transaction", "--exit-on-error", "-w", "--dbname="+conn)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
	cmd.Stdin = bytes.NewReader(dump)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.New("backup: pg_restore failed")
	}
	return nil
}

// NextRun is the next time at hour:00 in loc after now.
func NextRun(now time.Time, hour int, loc *time.Location) time.Time {
	l := now.In(loc)
	next := time.Date(l.Year(), l.Month(), l.Day(), hour, 0, 0, 0, loc)
	if !next.After(l) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// Describe is a short, secret-free label of a copy for the window.
func Describe(name string) string {
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, filePrefix), fileSuffix)
	t, err := time.Parse(stampForm, stamp)
	if err != nil {
		return name
	}
	return fmt.Sprintf("%s (UTC)", t.Format("2006-01-02 15:04"))
}
