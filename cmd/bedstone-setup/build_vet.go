//go:build assembly && a_vet

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/vet"
	"newmill-platform/internal/seeddemo"
)

// The vet build: its modules' tables, and a synthetic veterinary clinic with
// its staff, customers and sample records (seeddemo.Vet).
const buildBusiness = "veterinary clinic"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(vet.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Vet(ctx, pool, fieldKey, now)
}
