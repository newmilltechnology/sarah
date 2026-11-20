package server

import (
	"context"
	"time"

	"newmill-platform/internal/phiguard"
)

// Job is a periodic background job of the server process, such as the
// reminder run. It runs as an authz.SystemJob of the same Name (its reads
// are audited "system:<Name>"); Run gets the installed clinic. A Job's
// errors are logged by code only and the job runs again at its next tick.
type Job struct {
	Name  string
	Every time.Duration
	Run   func(ctx context.Context, tenantID string) error
}

// MinJobInterval is the shortest Every a job may ask for.
const MinJobInterval = time.Minute

// RunJobs runs each job every Every for tenantID until ctx ends: first one
// interval after start, never two runs of one job at once. A job with no
// Run, no Name or too short an interval is skipped.
func RunJobs(ctx context.Context, d Deps, jobs []Job, tenantID string) {
	if tenantID == "" {
		return
	}
	s := &server{deps: d}
	for _, j := range jobs {
		if j.Run == nil || j.Name == "" || j.Every < MinJobInterval {
			s.logAttr("job."+j.Name, "skipped", phiguard.ErrInvalid)
			continue
		}
		go func(j Job) {
			t := time.NewTicker(j.Every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if err := j.Run(ctx, tenantID); err != nil {
						s.logAttr("job."+j.Name, "error", phiguard.ClientOf(err).Code)
					}
				}
			}
		}(j)
	}
}
