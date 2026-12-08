//go:build assembly && a_swimschool

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/swimschool"
	"newmill-platform/internal/seeddemo"
)

// The swim school build: its modules' tables, and a synthetic swim school
// with a sample programme (Lite core: not HIPAA-covered).
const buildBusiness = "swim school"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(swimschool.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, _ time.Time) (string, string, error) {
	return seeddemo.SwimSchool(ctx, pool, fieldKey)
}
