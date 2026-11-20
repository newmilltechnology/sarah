package serverwire

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/server"
	"newmill-platform/internal/uploads"
	"newmill-platform/internal/uploads/pguploads"
)

// Files builds the upload path over pool, keeping sealed chunks under dir.
// Modules add their kinds to server.DataDeps.Uploads.
func Files(pool *pgxpool.Pool, fieldKey []byte, dir string) (*uploads.Service, error) {
	blobs, err := uploads.NewBlobs(dir, fieldKey)
	if err != nil {
		return nil, errors.New("upload folder")
	}
	svc, err := uploads.New(pguploads.New(pool), blobs, audit.NewWriter(pgstore.New(pool)), time.Now)
	if err != nil {
		return nil, errors.New("uploads")
	}
	return svc, nil
}

// uploadSweep abandons unfinished uploads once they are a day old.
func uploadSweep(files *uploads.Service) server.Job {
	return server.Job{Name: "uploads.sweep", Every: time.Hour, Run: func(ctx context.Context, tenantID string) error {
		_, err := files.Sweep(ctx, tenantID)
		return err
	}}
}
