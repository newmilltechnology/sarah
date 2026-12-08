//go:build assembly && a_nonprofit

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/nonprofit"
	"newmill-platform/internal/seeddemo"
)

// The nonprofit build: its modules' tables, and a synthetic nonprofit with
// its staff, customers and sample records (seeddemo.Nonprofit).
const buildBusiness = "nonprofit"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(nonprofit.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Nonprofit(ctx, pool, fieldKey, now)
}
