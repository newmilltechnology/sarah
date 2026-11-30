//go:build assembly && a_construction

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/seeddemo"
)

// The construction build: its modules' tables, and a synthetic
// construction company with its sample forms (Lite core: not HIPAA-covered).
const buildBusiness = "construction company"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(construction.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, _ time.Time) (string, string, error) {
	return seeddemo.Construction(ctx, pool, fieldKey)
}
