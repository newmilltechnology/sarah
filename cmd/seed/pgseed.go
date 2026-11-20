package main

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/tenancy"
)

// pgseed is the real database side of run. A password never enters a printed
// string: connection strings are parsed in memory and the pool is never logged.
type pgseed struct {
	pool *pgxpool.Pool
}

func (p *pgseed) ApplyCore(ctx context.Context, ownerDSN string) error {
	conn, err := pgx.Connect(ctx, ownerDSN)
	if err != nil {
		return fmt.Errorf("seed: connect as owner: %w", err)
	}
	defer conn.Close(ctx)
	all, err := allmigrations.FS()
	if err != nil {
		return err
	}
	return migrate.Up(ctx, conn, all)
}

func (p *pgseed) Seed(ctx context.Context, appDSN, clinicID, userID, passwordHash string, sealedSecret []byte, switchesJSON string) error {
	pool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		return fmt.Errorf("seed: open app pool: %w", err)
	}
	p.pool = pool

	return tenancy.WithTenant(ctx, pool, clinicID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic)
			 VALUES ($1, $2, true, $3, true)`,
			clinicID, clinicName, switchesJSON); err != nil {
			return fmt.Errorf("seed: insert tenant: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, totp_secret_enc, mfa_enabled, synthetic)
			 VALUES ($1, $2, $3, $4, 'admin', $5, $6, true, true)`,
			userID, clinicID, adminEmail, adminDisplayName, passwordHash, sealedSecret); err != nil {
			return fmt.Errorf("seed: insert admin user: %w", err)
		}
		return nil
	})
}

func (p *pgseed) Close() error {
	if p.pool != nil {
		p.pool.Close()
		p.pool = nil
	}
	return nil
}
