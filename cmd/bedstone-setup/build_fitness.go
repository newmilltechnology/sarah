//go:build assembly && a_fitness

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/fitness"
	"newmill-platform/internal/seeddemo"
)

// The fitness build: its modules' tables, and a synthetic fitness studio with
// its staff, customers and sample records (seeddemo.Fitness).
const buildBusiness = "fitness studio"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(fitness.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Fitness(ctx, pool, fieldKey, now)
}
