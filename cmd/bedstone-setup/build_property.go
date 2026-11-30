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
// company with a property, two units and a resident on a lease (Lite
// core: not HIPAA-covered).
const buildBusiness = "property company"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(property.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.Property(ctx, pool, fieldKey, now)
}
