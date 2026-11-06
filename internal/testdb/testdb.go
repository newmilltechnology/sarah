// Package testdb resets the PostgreSQL integration-test database without
// knowing the core or module table names in advance. It drops every table in
// the public schema that the current login owns, so module tables do not stay
// behind for the next migrate.Up.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const LockKey = "newmill-platform integration tests"

const DatabaseName = "newmill_test"

var ErrNotTestDatabase = errors.New("testdb: not the test database")

type DB interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func Reset(ctx context.Context, db DB) error {
	rows, err := db.Query(ctx, `SELECT current_database()`)
	if err != nil {
		return fmt.Errorf("testdb: check database: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("testdb: check database: %w", err)
		}
		return errors.New("testdb: check database: no database name")
	}
	var database string
	if err := rows.Scan(&database); err != nil {
		return fmt.Errorf("testdb: check database: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("testdb: check database: %w", err)
	}
	if database != DatabaseName {
		return ErrNotTestDatabase
	}

	rows, err = db.Query(ctx, `SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind IN ('r', 'p')
		  AND pg_get_userbyid(c.relowner) = current_user
		ORDER BY c.relname`)
	if err != nil {
		return fmt.Errorf("testdb: list tables: %w", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return fmt.Errorf("testdb: list tables: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("testdb: list tables: %w", err)
	}
	rows.Close()
	if len(names) == 0 {
		return nil
	}

	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, pgx.Identifier{name}.Sanitize())
	}
	statement := "DROP TABLE IF EXISTS " + strings.Join(quoted, ", ") + " CASCADE"
	if _, err := db.Exec(ctx, statement); err != nil {
		return fmt.Errorf("testdb: drop tables: %w", err)
	}
	return nil
}
