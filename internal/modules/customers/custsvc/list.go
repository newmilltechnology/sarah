package custsvc

import (
	"context"
	"sort"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/phiguard"
)

// ListStore returns every customer of a tenant. Implementations must be safe for
// concurrent use.
type ListStore interface {
	List(ctx context.Context, tenantID string) ([]customers.Customer, error)
}

// listAction is the audit action of a list read.
const listAction = "customers.list"

// List returns every customer of tenantID, sorted by LegalName and then ID. Each
// returned customer is a private copy made with cloneCustomer, and the method is
// safe for concurrent use.
func (m *MemoryStore) List(ctx context.Context, tenantID string) ([]customers.Customer, error) {
	_ = ctx
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]customers.Customer, 0)
	for k, c := range m.items {
		if k.tenantID != tenantID {
			continue
		}
		out = append(out, cloneCustomer(c))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LegalName != out[j].LegalName {
			return out[i].LegalName < out[j].LegalName
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// listAudit writes one list-read audit event into tenantID's chain. It returns
// the internal code when the write fails. The event carries ids and labels only.
func (s *Service) listAudit(ctx context.Context, tenantID, actorUserID, customerID string, oc outcome) error {
	if tenantID == "" {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	e := audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      listAction,
		ObjectType:  auditObjectType,
		ObjectID:    customerID,
		Outcome:     string(oc),
		Source:      auditSource,
	}
	if err := s.writer.Record(ctx, e); err != nil {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return nil
}

// ListSummaries returns the summaries of the customers in tenantID that
// actor may read, sorted by LegalName and then ID. The tenant guard is the same
// as resolve: an actor with no tenant gets custapi.ErrNotFound with no audit
// event, and a tenant other than the actor's own gets custapi.ErrNotFound with
// one cross_tenant_denied event in the actor's own chain, without touching the
// requested tenant's Policy or store.
//
// A store that does not implement ListStore, a failing Policy or a failing List
// returns the internal code with no data and writes one error event. Each
// returned customer is checked with the same P1 read decision and contact-read
// permission that check applies, then audited once with outcome allowed. A
// filtered customer is not audited. An empty result is an empty slice and a nil
// error.
func (s *Service) ListSummaries(ctx context.Context, tenantID string, actor authz.Actor) ([]custapi.Summary, error) {
	if actor.TenantID == "" {
		return nil, custapi.ErrNotFound
	}
	if tenantID != actor.TenantID {
		if err := s.listAudit(ctx, actor.TenantID, actor.UserID, "", outcomeCrossTenant); err != nil {
			return nil, err
		}
		return nil, custapi.ErrNotFound
	}

	listStore, ok := s.store.(ListStore)
	if !ok {
		_ = s.listAudit(ctx, tenantID, actor.UserID, "", outcomeError)
		return nil, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}

	policy, err := s.policies.Policy(ctx, tenantID)
	if err != nil {
		_ = s.listAudit(ctx, tenantID, actor.UserID, "", outcomeError)
		return nil, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}

	clients, err := listStore.List(ctx, tenantID)
	if err != nil {
		_ = s.listAudit(ctx, tenantID, actor.UserID, "", outcomeError)
		return nil, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}

	summaries := make([]custapi.Summary, 0, len(clients))
	for _, c := range clients {
		obj := authz.Object{TenantID: tenantID, Type: auditObjectType, ID: c.ID, ClientRef: c.ID}
		d := policy.Decide(actor, authz.ActionRead, obj, phiguard.P1)
		onTeam := policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, actor.UserID, c.ID)
		if !d.Allowed || !custperm.Allowed(actor.Role, onTeam, custperm.GroupContact, custperm.ActionRead) {
			continue
		}

		name := c.LegalName
		if c.PreferredName != "" {
			name = c.PreferredName
		}
		summary := custapi.Summary{ID: c.ID, DisplayName: name, Status: c.Status,
			LegalName: c.LegalName, PreferredName: c.PreferredName, DateOfBirth: c.DateOfBirth}

		if err := s.listAudit(ctx, tenantID, actor.UserID, c.ID, outcomeAllowed); err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}

	return summaries, nil
}
