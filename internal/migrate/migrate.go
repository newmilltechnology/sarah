// Package migrate applies versioned SQL migrations from one or more file
// systems to PostgreSQL, all recorded in a single schema_migrations table.
//
// Version ranges for migration file names:
//
//	core server/migrations:            0001-0999
//	internal/modules/clientrecord:     1001-1999
//	internal/modules/scheduling:       2001-2999
//
// each later module takes the next thousand. One schema_migrations table
// holds the applied versions of every one of them, unchanged.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"time"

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

// Merge returns a single read-only file system holding the top-level files of
// every input, ready to hand to FromFS, Up or Down unchanged. Subdirectories
// are ignored, as FromFS ignores them.
//
// Merge refuses, with an error that names the offending file and never its
// content, when the inputs hold no file system at all, when two inputs hold a
// file with the same name, or when two inputs hold any file for the same
// version number (for example 0003_a.up.sql in one and 0003_b.up.sql in
// another).
func Merge(fss ...fs.FS) (fs.FS, error) {
	if len(fss) == 0 {
		return nil, errors.New("migrate: nothing to merge: no migration file systems given")
	}
	files := make(map[string][]byte)
	var names []string
	versionSet := make(map[int64]int)
	versionFile := make(map[int64]string)
	for set, fsys := range fss {
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil {
			return nil, fmt.Errorf("migrate: read migration directory: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if _, ok := files[name]; ok {
				return nil, fmt.Errorf("migrate: file %q is held by more than one migration file system", name)
			}
			sql, err := fs.ReadFile(fsys, name)
			if err != nil {
				return nil, fmt.Errorf("migrate: read %q: %w", name, err)
			}
			if match := fileNameRE.FindStringSubmatch(name); match != nil {
				version, err := strconv.ParseInt(match[1], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("migrate: file %q has an unusable version: %w", name, err)
				}
				owner, held := versionSet[version]
				if held && owner != set {
					return nil, fmt.Errorf("migrate: version %d is held by %q and %q in different migration file systems",
						version, versionFile[version], name)
				}
				if !held {
					versionSet[version] = set
					versionFile[version] = name
				}
			}
			files[name] = sql
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return &mergedFS{names: names, files: files}, nil
}

var (
	_ fs.FS          = (*mergedFS)(nil)
	_ fs.ReadDirFS   = (*mergedFS)(nil)
	_ fs.ReadDirFile = (*mergedDir)(nil)
	_ fs.File        = (*mergedFile)(nil)
)

// mergedFS is the read-only result of Merge. It holds only the top-level
// files it was given and offers no way to change them.
type mergedFS struct {
	names []string
	files map[string][]byte
}

func (m *mergedFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return &mergedDir{fsys: m}, nil
	}
	sql, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &mergedFile{name: name, sql: sql}, nil
}

func (m *mergedFS) ReadDir(dir string) ([]fs.DirEntry, error) {
	if dir != "." {
		return nil, &fs.PathError{Op: "readdir", Path: dir, Err: fs.ErrNotExist}
	}
	entries := make([]fs.DirEntry, 0, len(m.names))
	for _, name := range m.names {
		entries = append(entries, fs.FileInfoToDirEntry(mergedFileInfo{name: name, size: int64(len(m.files[name]))}))
	}
	return entries, nil
}

// mergedDir is the root directory of a mergedFS.
type mergedDir struct {
	fsys  *mergedFS
	table []fs.DirEntry
	off   int
}

func (d *mergedDir) Stat() (fs.FileInfo, error) {
	return mergedFileInfo{name: ".", isDir: true}, nil
}

func (d *mergedDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: errors.New("is a directory")}
}

func (d *mergedDir) Close() error { return nil }

func (d *mergedDir) ReadDir(count int) ([]fs.DirEntry, error) {
	if d.table == nil {
		entries, err := d.fsys.ReadDir(".")
		if err != nil {
			return nil, err
		}
		d.table = entries
	}
	rest := d.table[d.off:]
	if count <= 0 {
		d.off = len(d.table)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	if count > len(rest) {
		count = len(rest)
	}
	d.off += count
	return rest[:count], nil
}

// mergedFile is one file of a mergedFS, read from the start each time.
type mergedFile struct {
	name string
	sql  []byte
	off  int
}

func (f *mergedFile) Stat() (fs.FileInfo, error) {
	return mergedFileInfo{name: f.name, size: int64(len(f.sql))}, nil
}

func (f *mergedFile) Read(p []byte) (int, error) {
	if f.off >= len(f.sql) {
		return 0, io.EOF
	}
	n := copy(p, f.sql[f.off:])
	f.off += n
	return n, nil
}

func (f *mergedFile) Close() error { return nil }

// mergedFileInfo describes an entry of a mergedFS: the root is a directory,
// every file is regular, read-only and never changes after the merge.
type mergedFileInfo struct {
	name  string
	size  int64
	isDir bool
}

func (i mergedFileInfo) Name() string { return i.name }

func (i mergedFileInfo) Size() int64 { return i.size }

func (i mergedFileInfo) Mode() fs.FileMode {
	if i.isDir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}

func (i mergedFileInfo) ModTime() time.Time { return time.Time{} }

func (i mergedFileInfo) IsDir() bool { return i.isDir }

func (i mergedFileInfo) Sys() any { return nil }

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
