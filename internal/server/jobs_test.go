package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunJobsSkipsBadJobsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ran atomic.Int32
	bad := []Job{
		{Name: "", Every: time.Hour, Run: func(context.Context, string) error { ran.Add(1); return nil }},
		{Name: "fast", Every: time.Millisecond, Run: func(context.Context, string) error { ran.Add(1); return nil }},
		{Name: "norun", Every: time.Hour},
	}
	RunJobs(ctx, Deps{}, bad, "SYNTH-clinic")
	RunJobs(ctx, Deps{}, []Job{{Name: "ok", Every: time.Hour, Run: func(context.Context, string) error { ran.Add(1); return nil }}}, "")
	time.Sleep(50 * time.Millisecond)
	cancel()
	if ran.Load() != 0 {
		t.Fatalf("a bad job, or a job with no clinic, ran %d times", ran.Load())
	}
}
