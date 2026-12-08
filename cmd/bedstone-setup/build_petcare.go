//go:build assembly && a_petcare

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/petcare"
	"newmill-platform/internal/seeddemo"
)

// The petcare build: its modules' tables, and a synthetic pet care business with
// its staff, customers and sample records (seeddemo.PetCare).
const buildBusiness = "pet care business"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(petcare.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.PetCare(ctx, pool, fieldKey, now)
}
