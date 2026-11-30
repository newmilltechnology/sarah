//go:build assembly && a_neutral

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/seeddemo"
)

// The neutral build: the core's and the neutral base modules' tables, and
// a synthetic neutral business (Lite core: not HIPAA-covered).
const buildBusiness = "business"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(neutral.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, _ time.Time) (string, string, error) {
	return seeddemo.Neutral(ctx, pool, fieldKey)
}
