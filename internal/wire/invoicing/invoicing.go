// Package invoicing is the invoicing module's wiring.
package invoicing

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	invoicingm "newmill-platform/internal/modules/invoicing"
	"newmill-platform/internal/modules/invoicing/invhttp"
	"newmill-platform/internal/modules/invoicing/invpg"
	"newmill-platform/internal/modules/invoicing/invsvc"
	invmigrations "newmill-platform/internal/modules/invoicing/migrations"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/wire/wireutil"
)

// Module is quotes and invoices, a neutral base module. Issuing an invoice
// posts one charge to payments and voiding voids it; payments keeps
// payments, refunds and balances. Prices come from the caller. An issued
// invoice's PDF is filed through documents on the owner type
// invoicing.invoice, which this module registers in its Data hook.
func Module() module.Module {
	return module.Module{Name: invsvc.ServiceName, Requires: []string{"payments", documents.Name}, Migrations: invmigrations.FS,
		Settings: invoicingm.Settings, Data: data}
}

// data builds the service over payments' and documents' services,
// registers the invoice owner type with documents (before documents' Jobs
// hook freezes the registry), publishes the service as invsvc.ServiceName
// for layers after it (estimates, later), and mounts the staff routes.
func data(c *module.Context) error {
	pay, ok := module.Get[*paysvc.Service](c, paysvc.ServiceName)
	docs, ok2 := module.Get[*documents.Service](c, documents.ServiceName)
	if !ok || !ok2 || docs == nil || c.Settings == nil {
		return errors.New("invoicing needs payments, documents and settings")
	}
	store, err := invpg.New(c.Pool)
	if err != nil {
		return errors.New("invoicing store")
	}
	svc, err := invsvc.New(invsvc.Deps{Store: store, Policies: pgpolicy.New(c.Pool),
		Writer: audit.NewWriter(pgstore.New(c.Pool)), Charges: pay, Files: invoicePDFs{docs: docs},
		Config: c.Settings, Clock: time.Now, Zone: time.Local})
	if err != nil {
		return errors.New("invoicing service")
	}
	if err := addInvoiceOwner(docs, svc); err != nil {
		return errors.New("invoicing documents owner")
	}
	if err := c.Provide(invsvc.ServiceName, svc); err != nil {
		return errors.New("invoicing service name")
	}
	wireutil.AddRoutes(c, invhttp.Routes(svc))
	return nil
}

// addInvoiceOwner registers invoicing.invoice with documents. The checks
// are invoicing's own: the invoice exists in the tenant, and the core's
// guard on a P1 object allows the read or write, audited by invoicing.
func addInvoiceOwner(docs *documents.Service, svc *invsvc.Service) error {
	return docs.Owners().AddOwner(documents.Owner{Type: invoicingm.OwnerInvoice, Module: "invoicing", Class: phiguard.P1,
		Exists: svc.OwnerExists, MayRead: svc.MayRead, MayWrite: svc.MayWrite})
}

// invoicePDFs files an invoice's PDF through documents.Put, as the staff
// member who issued it or asked for it again.
type invoicePDFs struct{ docs *documents.Service }

func (p invoicePDFs) PutPDF(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, body []byte) (string, error) {
	d, err := p.docs.Put(ctx, a, documents.Put{OwnerType: ownerType, OwnerID: ownerID, Title: title,
		ContentType: "application/pdf", Body: body})
	if err != nil {
		return "", err
	}
	return d.ID, nil
}
