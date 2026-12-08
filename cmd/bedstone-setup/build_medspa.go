//go:build assembly && a_medspa

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/medspa"
	"newmill-platform/internal/seeddemo"
)

// The medspa build: its modules' tables, and a synthetic med spa with
// its staff, customers and sample records (seeddemo.MedSpa).
const buildBusiness = "med spa"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(medspa.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.MedSpa(ctx, pool, fieldKey, now)
}
