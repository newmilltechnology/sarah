package authz

import "errors"

// SystemJob names a background job of the server process, such as the
// reminder run, when it reads records with no staff member behind it. It is
// in-process only: no route takes one, so nothing outside the server can act
// as a job. A job's reads go through narrow methods of their own (never
// Decide), each audited with no actor user and Source "system:<Name>".
type SystemJob struct {
	Name string
}

// ErrNoJob is returned for a SystemJob with no name.
var ErrNoJob = errors.New("authz: system job has no name")

// Source is the audit Source of the job's events.
func (j SystemJob) Source() string { return "system:" + j.Name }

// Check refuses a job with no name.
func (j SystemJob) Check() error {
	if j.Name == "" {
		return ErrNoJob
	}
	return nil
}
