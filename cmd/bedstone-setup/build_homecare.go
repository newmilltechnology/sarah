//go:build assembly && a_homecare

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/homecare"
	"newmill-platform/internal/seeddemo"
)

// The homecare build: its modules' tables, and a synthetic home care agency with
// its staff, customers and sample records (seeddemo.HomeCare).
const buildBusiness = "home care agency"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(homecare.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.HomeCare(ctx, pool, fieldKey, now)
}
