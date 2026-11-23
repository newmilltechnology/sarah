package serverwire

import (
	"context"
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/modules/ai/aihttp"
	"newmill-platform/internal/modules/ai/aimigrations"
	"newmill-platform/internal/modules/ai/aipg"
	"newmill-platform/internal/modules/ai/llamacpp"
	"newmill-platform/internal/server"
)

// AIModule is the AI gateway, a neutral base module (API v1, 2026-11-23).
// It comes right after reporting, so every module after it may add its own
// actions to the registry it publishes as ai.ServiceName ("ai"), when
// module.Get finds it (no Requires entry). It owns its two tables and
// nothing else: each action's Input reads through its own module's service
// as the signed-in person.
//
// Its backend is a llama.cpp server on this machine, from the module's own
// configuration (NEWMILL_M_AI_ENDPOINT, NEWMILL_M_AI_MODEL_SHA256,
// NEWMILL_M_AI_KEY_ENV). An endpoint that is not a loopback address, or a
// model that answers with another sha256, stops start-up. With no endpoint
// set the module stays wired and its suggestion routes answer 503
// "unavailable".
//
// Jobs closes the registry (every Data hook has run) and adds the purge,
// every minute, as the system job "ai". Start runs the worker until the
// server's context ends.
func AIModule() module.Module {
	var svc *ai.Service
	return module.Module{Name: "ai", Migrations: aimigrations.FS, Settings: ai.Settings,
		Data: func(c *module.Context) error {
			reg := ai.NewRegistry()
			if err := c.Provide(ai.ServiceName, reg); err != nil {
				return errors.New("ai registry")
			}
			be, configured, err := llamacpp.FromEnv(c.Env)
			if err != nil {
				return errors.New("ai backend: the endpoint must be a loopback address with a pinned model sha256")
			}
			var backend ai.Backend // nil unless configured: never a typed nil
			if configured {
				if err := be.CheckAtStart(context.Background()); err != nil {
					return errors.New("ai backend: the model does not match its pinned sha256")
				}
				backend = be
			}
			if c.Pool == nil {
				addRoutes(c, aihttp.Routes(aihttp.Deps{}))
				return nil
			}
			var set ai.SettingsReader
			if c.Settings != nil {
				set = c.Settings
			}
			s, err := ai.New(ai.Deps{Registry: reg, Store: aipg.New(c.Pool), Policies: pgpolicy.New(c.Pool),
				Auditor: audit.NewWriter(pgstore.New(c.Pool)), Settings: set, FieldKey: c.FieldKey, Backend: backend})
			if err != nil {
				return errors.New("ai service")
			}
			svc = s
			addRoutes(c, aihttp.Routes(aihttp.Deps{AI: s}))
			return nil
		},
		Jobs: func(c *module.Context) []server.Job {
			if reg, ok := module.Get[*ai.Registry](c, ai.ServiceName); ok {
				reg.Close()
			}
			if svc == nil {
				// No service: a job with no Run, which RunJobs skips.
				return []server.Job{{Name: ai.JobName, Every: ai.PurgeEvery}}
			}
			return []server.Job{svc.PurgeJob()}
		},
		Start: func(ctx context.Context, _ *module.Context) {
			if svc != nil && svc.Available() {
				go svc.RunWorker(ctx)
			}
		}}
}
