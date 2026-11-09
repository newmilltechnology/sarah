package guard

import (
	"context"
	"errors"
	"fmt"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

const (
	OutcomeAllowed     = "allowed"
	OutcomeDenied      = "denied"
	OutcomeNotFound    = "not_found"
	OutcomeCrossTenant = "cross_tenant_denied"
	OutcomeError       = "error"
)

const (
	actionCrossTenant = "authz.cross_tenant"
	actionError       = "authz.error"
	actionNotFound    = "authz.not_found"
)

var ErrMissingDependency = errors.New("guard: missing dependency")

type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

type CheckOptions struct {
	Hidden bool
}

type Guard struct {
	policies Policies
	writer   *audit.Writer
	source   string
}

func New(p Policies, w *audit.Writer, source string) (*Guard, error) {
	if p == nil {
		return nil, fmt.Errorf("guard: New: %w: policies", ErrMissingDependency)
	}
	if w == nil {
		return nil, fmt.Errorf("guard: New: %w: writer", ErrMissingDependency)
	}
	return &Guard{policies: p, writer: w, source: source}, nil
}

func (g *Guard) Check(ctx context.Context, tenantID string, actor authz.Actor, act authz.Action, obj authz.Object, class phiguard.Class, opts CheckOptions) error {
	if actor.TenantID != tenantID || obj.TenantID != tenantID {
		if err := g.record(ctx, actor.TenantID, actor.UserID, actionCrossTenant, obj.Type, obj.ID, OutcomeCrossTenant); err != nil {
			return clientError(phiguard.ErrNotFound)
		}
		return clientError(phiguard.ErrNotFound)
	}

	policy, err := g.policies.Policy(ctx, tenantID)
	if err != nil {
		_ = g.record(ctx, tenantID, actor.UserID, actionError, obj.Type, obj.ID, OutcomeError)
		return clientError(phiguard.ErrInternal)
	}

	d := policy.Decide(actor, act, obj, class)
	if !d.Allowed {
		target := phiguard.ErrForbidden
		if opts.Hidden {
			target = phiguard.ErrNotFound
		}
		if err := g.record(ctx, tenantID, actor.UserID, d.AuditAction, obj.Type, obj.ID, OutcomeDenied); err != nil {
			return clientError(target)
		}
		return clientError(target)
	}

	if d.Audit {
		if err := g.record(ctx, tenantID, actor.UserID, d.AuditAction, obj.Type, obj.ID, OutcomeAllowed); err != nil {
			return clientError(phiguard.ErrInternal)
		}
	}
	return nil
}

func (g *Guard) NotFound(ctx context.Context, tenantID string, actor authz.Actor, obj authz.Object) error {
	if err := g.record(ctx, tenantID, actor.UserID, actionNotFound, obj.Type, obj.ID, OutcomeNotFound); err != nil {
		return clientError(phiguard.ErrNotFound)
	}
	return clientError(phiguard.ErrNotFound)
}

func (g *Guard) record(ctx context.Context, tenantID, actorUserID, action, objectType, objectID, outcome string) error {
	if tenantID == "" {
		return errors.New("guard: empty tenant id")
	}
	e := audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      action,
		ObjectType:  objectType,
		ObjectID:    objectID,
		Outcome:     outcome,
		Source:      g.source,
	}
	return g.writer.Record(ctx, e)
}

func clientError(code phiguard.Code) error {
	return &phiguard.ClientError{Code: code}
}
