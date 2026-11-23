package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/server"
)

// Hard ceilings the settings live within.
const (
	// QueueCap is the in-memory queue's size: the most ai.max_queued allows.
	QueueCap = 200
	// MaxWorkers is the most ai.max_concurrent allows.
	MaxWorkers = 4
	// PurgeEvery is how often the purge job runs.
	PurgeEvery = time.Minute
)

// job is one queued request. Its parts are content: they live in memory
// only, from the request to the worker, and are never stored or logged.
type job struct {
	tenantID, id string
	act          Action
	parts        []Part
}

// String shows ids only.
func (j job) String() string { return "ai.job{ID:" + j.id + "}" }

// GoString shows ids only.
func (j job) GoString() string { return j.String() }

// RunWorker runs queued requests on the backend until ctx ends, at most
// ai.max_concurrent at once (read for each request's tenant). It blocks;
// the module's Start hook runs it in its own goroutine.
func (s *Service) RunWorker(ctx context.Context) {
	done := make(chan struct{}, MaxWorkers)
	running := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			running--
			continue
		case j := <-s.queue:
			limit := intOf(ctx, s.d.Settings, j.tenantID, SettingMaxConcurrent)
			for running >= limit {
				select {
				case <-ctx.Done():
					return
				case <-done:
					running--
				}
			}
			running++
			go func(j job) {
				s.process(ctx, j)
				done <- struct{}{}
			}(j)
		}
	}
}

// Drain runs every request queued now, one after another, and returns how
// many it took; for tests and tools that run no worker.
func (s *Service) Drain(ctx context.Context) int {
	n := 0
	for {
		select {
		case j := <-s.queue:
			s.process(ctx, j)
			n++
		default:
			return n
		}
	}
}

// systemEvent is an event the worker writes: no actor user, the system
// job's source.
func systemEvent(tenantID, action, id, outcome string) audit.Event {
	return audit.Event{TenantID: tenantID, Action: action, ObjectType: ObjectSuggestion, ObjectID: id,
		Outcome: outcome, Source: System.Source()}
}

// process runs one request: build the prompt, ask the backend, hold the
// answer to the action's shape, seal it, audit ai.complete, store it. Any
// failure is audited as ai.failed with its code and stores no output.
func (s *Service) process(ctx context.Context, j job) {
	start := s.d.Clock().UTC()
	if err := s.d.Store.Start(ctx, j.tenantID, j.id, start); err != nil {
		return // expired or purged while it waited
	}
	be := s.d.Backend
	f := Finish{}
	if be != nil {
		f.Backend = be.Name()
		f.ModelID, f.ModelSHA256 = be.Model()
	}
	fail := func(code phiguard.Code) {
		f.Status, f.Code, f.At = StatusFailed, string(code), s.d.Clock().UTC()
		_ = s.d.Auditor.Record(ctx, systemEvent(j.tenantID, ActionFailed, j.id, string(code)))
		_ = s.d.Store.Finish(ctx, j.tenantID, j.id, f)
	}
	if be == nil {
		fail(CodeUnavailable)
		return
	}
	timeout := time.Duration(intOf(ctx, s.d.Settings, j.tenantID, SettingRequestTimeout)) * time.Second
	prompt, err := buildPrompt(j.act, j.parts, intOf(ctx, s.d.Settings, j.tenantID, SettingMaxOutputTokens))
	if err != nil {
		fail(phiguard.ErrInternal)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	out, usage, err := be.Complete(cctx, prompt)
	timedOut := errors.Is(cctx.Err(), context.DeadlineExceeded)
	cancel()
	// A late model's id may have been learnt during the call.
	f.ModelID, f.ModelSHA256 = be.Model()
	f.TokensIn, f.TokensOut = usage.TokensIn, usage.TokensOut
	if err != nil {
		switch code := phiguard.ClientOf(err).Code; {
		case timedOut || code == CodeTimeout:
			fail(CodeTimeout)
		case code == CodeInvalidOutput:
			fail(CodeInvalidOutput)
		default:
			fail(CodeUnavailable)
		}
		return
	}
	so, err := checkOutput(j.act, out.Content)
	if err != nil {
		fail(CodeInvalidOutput)
		return
	}
	plain, err := json.Marshal(so)
	if err != nil {
		fail(phiguard.ErrInternal)
		return
	}
	sum := sha256.Sum256(plain)
	enc, err := fieldcrypt.Seal(s.d.FieldKey, plain, OutputAAD(j.tenantID, j.id))
	if err != nil {
		fail(phiguard.ErrInternal)
		return
	}
	now := s.d.Clock().UTC()
	ttl := time.Duration(intOf(ctx, s.d.Settings, j.tenantID, SettingSuggestionTTL)) * time.Minute
	if err := s.d.Auditor.Record(ctx, systemEvent(j.tenantID, ActionComplete, j.id, StatusReady)); err != nil {
		fail(phiguard.ErrInternal) // fail closed: no audit, no output
		return
	}
	f.Status, f.At, f.OutputSHA256 = StatusReady, now, hex.EncodeToString(sum[:])
	f.Output = &OutputRow{TenantID: j.tenantID, RequestID: j.id, OutputEnc: enc, ExpiresAt: now.Add(ttl)}
	_ = s.d.Store.Finish(ctx, j.tenantID, j.id, f)
}

// PurgeJob is the purge, every minute, as the system job "ai": outputs
// that expired, or whose suggestion was decided, are blanked; ready ones
// past their time become expired; requests stuck queued or running past
// twice the time limit fail with timeout.
func (s *Service) PurgeJob() server.Job {
	return server.Job{Name: JobName, Every: PurgeEvery, Run: s.purge}
}

func (s *Service) purge(ctx context.Context, tenantID string) error {
	if err := System.Check(); err != nil {
		return err
	}
	now := s.d.Clock().UTC()
	timeout := time.Duration(intOf(ctx, s.d.Settings, tenantID, SettingRequestTimeout)) * time.Second
	if _, err := s.d.Store.Purge(ctx, tenantID, now, now.Add(-2*timeout-time.Minute)); err != nil {
		return clientErr(phiguard.ErrInternal)
	}
	return nil
}
