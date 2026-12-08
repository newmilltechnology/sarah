//go:build assembly && a_trades

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/trades"
	"newmill-platform/internal/seeddemo"
)

// The trades build: its modules' tables, and a synthetic trades business with
// its staff, customers and sample records (seeddemo.Trades).
const buildBusiness = "trades business"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(trades.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Trades(ctx, pool, fieldKey, now)
}
