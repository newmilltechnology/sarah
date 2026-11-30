//go:build assembly && a_clinic

package main

import (
	"context"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/seeddemo"
)

// The clinic build: its modules' tables and the synthetic clinic,
// HIPAA-covered because the clinic runs on the Full core.
const buildBusiness = "clinic"

func buildMigrations() (fs.FS, error) { return assemblyMigrations(clinic.Modules()) }

func buildSeed(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	return seeddemo.ClinicWith(ctx, pool, fieldKey, time.Local, now, clinic.Full())
}
