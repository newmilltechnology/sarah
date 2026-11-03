package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

type Migration struct {
	Version int64
	Name    string
	UpSQL   string
	DownSQL string
}

var fileNameRE = regexp.MustCompile(`^([0-9]+)_([a-z0-9_]+)\.(up|down)\.sql$`)

const schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version bigint PRIMARY KEY,
	name text NOT NULL,
	applied_at timestamptz NOT NULL DEFAULT now()
)`

func FromFS(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("migrate: read migration directory: %w", err)
	}
	byVersion := make(map[int64]*Migration)
	var versions []int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := fileNameRE.FindStringSubmatch(entry.Name())
		if match == nil {
			return nil, fmt.Errorf("migrate: file %q does not match NNNN_name.up.sql or NNNN_name.down.sql", entry.Name())
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("migrate: file %q has an unusable version: %w", entry.Name(), err)
		}
		mig := byVersion[version]
		if mig == nil {
			mig = &Migration{Version: version, Name: match[2]}
			byVersion[version] = mig
			versions = append(versions, version)
		}
		if mig.Name != match[2] {
			return nil, fmt.Errorf("migrate: version %d is named %q and %q", version, mig.Name, match[2])
		}
		sql, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("migrate: read %q: %w", entry.Name(), err)
		}
		switch match[3] {
		case "up":
			if mig.UpSQL != "" {
				return nil, fmt.Errorf("migrate: version %d has more than one up file", version)
			}
			mig.UpSQL = string(sql)
		case "down":
			if mig.DownSQL != "" {
				return nil, fmt.Errorf("migrate: version %d has more than one down file", version)
			}
			mig.DownSQL = string(sql)
		}
	}
	if len(versions) == 0 {
		return nil, errors.New("migrate: no migrations found")
	}
	slices.Sort(versions)
	migs := make([]Migration, 0, len(versions))
	for _, version := range versions {
		mig := byVersion[version]
		if mig.UpSQL == "" {
			return nil, fmt.Errorf("migrate: version %d (%s) has no up file", version, mig.Name)
		}
		if mig.DownSQL == "" {
			return nil, fmt.Errorf("migrate: version %d (%s) has no down file", version, mig.Name)
		}
		migs = append(migs, *mig)
	}
	return migs, nil
}

func Up(ctx context.Context, pool Pool, fsys fs.FS) error {
	migs, err := FromFS(fsys)
	if err != nil {
		return err
	}
	if err := ensureSchemaMigrations(ctx, pool); err != nil {
		return err
	}
	var applied map[int64]string
	if err := withTx(ctx, pool, func(tx pgx.Tx) (err error) {
		applied, err = appliedVersions(ctx, tx)
		return err
	}); err != nil {
		return fmt.Errorf("migrate: read applied versions: %w", err)
	}
	known := make(map[int64]struct{}, len(migs))
	for _, mig := range migs {
		known[mig.Version] = struct{}{}
	}
	for version := range applied {
		if _, ok := known[version]; !ok {
			return fmt.Errorf("migrate: version %d is applied but not in the migration set", version)
		}
	}
	for _, mig := range migs {
		if _, ok := applied[mig.Version]; ok {
			continue
		}
		if err := withTx(ctx, pool, func(tx pgx.Tx) error {
			if err := execSQL(ctx, tx, mig.UpSQL); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, mig.Version, mig.Name)
			return err
		}); err != nil {
			return fmt.Errorf("migrate: apply %d_%s: %w", mig.Version, mig.Name, err)
		}
	}
	return nil
}

// Down rolls back the most recently applied migration and reports whether one was rolled back.
func Down(ctx context.Context, pool Pool, fsys fs.FS) (bool, error) {
	migs, err := FromFS(fsys)
	if err != nil {
		return false, err
	}
	if err := ensureSchemaMigrations(ctx, pool); err != nil {
		return false, err
	}
	var applied map[int64]string
	if err := withTx(ctx, pool, func(tx pgx.Tx) (err error) {
		applied, err = appliedVersions(ctx, tx)
		return err
	}); err != nil {
		return false, fmt.Errorf("migrate: read applied versions: %w", err)
	}
	known := make(map[int64]struct{}, len(migs))
	for _, mig := range migs {
		known[mig.Version] = struct{}{}
	}
	for version := range applied {
		if _, ok := known[version]; !ok {
			return false, fmt.Errorf("migrate: version %d is applied but not in the migration set", version)
		}
	}
	var last Migration
	found := false
	for _, mig := range migs {
		if _, ok := applied[mig.Version]; ok {
			last = mig
			found = true
		}
	}
	if !found {
		return false, nil
	}
	if err := withTx(ctx, pool, func(tx pgx.Tx) error {
		if err := execSQL(ctx, tx, last.DownSQL); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM schema_migrations WHERE version = $1`, last.Version)
		return err
	}); err != nil {
		return false, fmt.Errorf("migrate: roll back %d_%s: %w", last.Version, last.Name, err)
	}
	return true, nil
}

func withTx(ctx context.Context, pool Pool, fn func(tx pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func ensureSchemaMigrations(ctx context.Context, pool Pool) error {
	if err := withTx(ctx, pool, func(tx pgx.Tx) error {
		return execSQL(ctx, tx, schemaMigrationsDDL)
	}); err != nil {
		return fmt.Errorf("migrate: create schema_migrations: %w", err)
	}
	return nil
}

func appliedVersions(ctx context.Context, tx pgx.Tx) (map[int64]string, error) {
	rows, err := tx.Query(ctx, `SELECT version, name FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := make(map[int64]string)
	for rows.Next() {
		var version int64
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return nil, err
		}
		applied[version] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return applied, nil
}

func execSQL(ctx context.Context, tx pgx.Tx, sql string) error {
	if _, err := tx.Conn().PgConn().Exec(ctx, sql).ReadAll(); err != nil {
		return err
	}
	return nil
}
