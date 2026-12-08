//go:build assembly && a_accounting

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/accounting"
	"newmill-platform/internal/seeddemo"
)

// The accounting build: its modules' tables, and a synthetic accounting firm with
// its staff, customers and sample records (seeddemo.Accounting).
const buildBusiness = "accounting firm"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(accounting.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Accounting(ctx, pool, fieldKey, now)
}
