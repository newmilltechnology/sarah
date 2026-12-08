//go:build assembly && a_allied

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/allied"
	"newmill-platform/internal/seeddemo"
)

// The allied build: its modules' tables, and a synthetic allied health practice with
// its staff, customers and sample records (seeddemo.Allied).
const buildBusiness = "allied health practice"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(allied.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Allied(ctx, pool, fieldKey, now)
}
