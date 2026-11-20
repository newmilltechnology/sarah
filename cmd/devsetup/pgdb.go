package main

import (
	"context"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
)

// pgdb is the real database side of run. A superuser password never enters a
// connection string: every connection is parsed from a secretless string and
// then has its User and Password fields set in memory.
type pgdb struct {
	conn *pgx.Conn
}

// connectAs parses a connection config that holds no secret and then sets
// the credentials on it.
func connectAs(database, user, password string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("host=localhost port=5432 dbname=" + database + " sslmode=disable")
	if err != nil {
		return nil, err
	}
	cfg.User = user
	cfg.Password = password
	return pgx.ConnectConfig(context.Background(), cfg)
}

func (p *pgdb) Connect(user, password string) error {
	conn, err := connectAs(superDB, user, password)
	if err != nil {
		return err
	}
	p.conn = conn
	return nil
}

func (p *pgdb) RoleExists(name string) (bool, error) {
	var exists bool
	err := p.conn.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, name).Scan(&exists)
	return exists, err
}

func (p *pgdb) DatabaseExists(name string) (bool, error) {
	var exists bool
	err := p.conn.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists)
	return exists, err
}

func (p *pgdb) Exec(statement string) error {
	_, err := p.conn.Exec(context.Background(), statement)
	return err
}

func (p *pgdb) MigrateAs(owner, password string) error {
	conn, err := connectAs(devDB, owner, password)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	all, err := allmigrations.FS()
	if err != nil {
		return err
	}
	return migrate.Up(context.Background(), conn, all)
}

func (p *pgdb) Close() error {
	if p.conn == nil {
		return nil
	}
	return p.conn.Close(context.Background())
}
