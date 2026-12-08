//go:build assembly && a_law

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/law"
	"newmill-platform/internal/seeddemo"
)

// The law build: its modules' tables, and a synthetic law firm with
// its staff, customers and sample records (seeddemo.Law).
const buildBusiness = "law firm"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(law.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Law(ctx, pool, fieldKey, now)
}
