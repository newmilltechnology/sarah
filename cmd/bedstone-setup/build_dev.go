//go:build !assembly

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/seeddemo"
)

// The development build: every module's tables and the synthetic clinic,
// not HIPAA-covered, so every setting can be tried (Nicky, 2026-11-20).
const buildBusiness = "clinic"

func buildMigrations() (fs.FS, error) { return allmigrations.FS() }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.ClinicWith(ctx, pool, fieldKey, time.Local, now, false)
}
