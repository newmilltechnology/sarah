//go:build assembly && a_autorepair

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/autorepair"
	"newmill-platform/internal/seeddemo"
)

// The autorepair build: its modules' tables, and a synthetic auto repair shop with
// its staff, customers and sample records (seeddemo.AutoRepair).
const buildBusiness = "auto repair shop"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(autorepair.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.AutoRepair(ctx, pool, fieldKey, now)
}
