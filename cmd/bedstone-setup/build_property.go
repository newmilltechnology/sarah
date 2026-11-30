//go:build assembly && a_property

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/seeddemo"
)

// The property build: its modules' tables and a synthetic property
// company (Lite core: not HIPAA-covered).
const buildBusiness = "property company"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(property.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, _ time.Time) (string, string, error) {
	return seeddemo.Property(ctx, pool, fieldKey)
}
