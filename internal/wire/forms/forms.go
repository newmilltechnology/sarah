// Package forms is the forms module's wiring. The forms packages import
// no other module; the adapters here are their only link to documents and
// the portal.
package forms

import (
	"context"
	"errors"
	"html/template"
	"net/http"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/documents"
	formsm "newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formshttp"
	"newmill-platform/internal/modules/forms/formspdf"
	"newmill-platform/internal/modules/forms/formspg"
	"newmill-platform/internal/modules/forms/formsportal"
	"newmill-platform/internal/modules/forms/formsvc"
	formsmigrations "newmill-platform/internal/modules/forms/migrations"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/wire/wireutil"
)

// formsLinkOwnerType is the owner type of a forms.sign link's subject: the
// person the portal checks the date of birth of. A response signed through
// a link must belong to that person's record of this type.
const formsLinkOwnerType = "customer"

// Module is forms and e-signature: versioned form templates, responses on
// any owner the documents module knows, and signatures whose PDF is kept
// through documents. The forms packages import no other module; the
// adapters in this package are their only link to documents and the
// portal. In a build it comes after documents and, when the build has the
// portal, after the portal, so it can register the forms.sign link
// purpose.
func Module() module.Module {
	return module.Module{Name: "forms", Requires: []string{"documents"}, Migrations: formsmigrations.FS,
		Settings: formsm.Settings, Data: data}
}

// data builds the forms service over documents' owner registry and
// document store, mounts its staff routes, registers forms.sign with the
// portal when the build has one, and publishes the service as
// wireutil.ServiceForms. Forms adds no owner type of its own: a response
// and its signed PDF sit on an owner another module registers (a
// customer). Owners are looked up when used, so the registry may be
// filled by modules after this one, up to documents' Jobs hook, which
// freezes it. The documents service gets the upload path in that same
// hook; until then, and in a build with no data folder, documents refuses
// the PDF and the signature stays recorded with its document hash and no
// PDF (staff can make it later).
func data(c *module.Context) error {
	docs, ok := module.Get[*documents.Service](c, documents.ServiceName)
	if !ok {
		return errors.New("forms needs documents")
	}
	owners := func(typ string) (formsvc.Owner, bool) {
		o, ok := docs.Owners().Owner(typ)
		if !ok {
			return formsvc.Owner{}, false
		}
		return formsvc.Owner{Class: o.Class, Exists: o.Exists, MayRead: o.MayRead, MayWrite: o.MayWrite}, true
	}
	relay := c.Deps.Relay
	svc, err := formsvc.New(formsvc.Config{Store: formspg.New(c.Pool), Owners: owners, Files: files(docs), Render: formspdf.Render,
		Settings: c.Settings, Writer: audit.NewWriter(pgstore.New(c.Pool)), FieldKey: c.FieldKey, Source: "server",
		LinkOwnerType: formsLinkOwnerType,
		Kick: func(tenantID string) {
			if relay != nil {
				_, _ = relay.Run(context.Background(), tenantID)
			}
		}})
	if err != nil {
		return errors.New("forms service")
	}
	if purposes, ok := module.Get[*portal.Purposes](c, wireutil.ServicePortalPurposes); ok {
		p, err := signPurpose(svc)
		if err != nil || purposes.Register(p) != nil {
			return errors.New("forms link purpose")
		}
	}
	if err := c.Provide(wireutil.ServiceForms, svc); err != nil {
		return errors.New("forms service name")
	}
	wireutil.AddRoutes(c, formshttp.Routes(svc))
	return nil
}

// files stores a signed PDF as a document on the response's owner and
// reads a stored document's SHA-256 back, both as the acting staff member,
// so documents applies its own and the owner's checks.
func files(docs *documents.Service) formsvc.Files {
	return formsvc.FileFuncs{
		PutFunc: func(ctx context.Context, a authz.Actor, ownerType, ownerID, title string, pdf []byte) (string, error) {
			d, err := docs.Put(ctx, a, documents.Put{OwnerType: ownerType, OwnerID: ownerID, Title: title,
				ContentType: "application/pdf", Body: pdf})
			return d.ID, err
		},
		SHA256Func: func(ctx context.Context, a authz.Actor, id string) (string, error) {
			d, err := docs.Get(ctx, a, id)
			return d.SHA256, err
		},
	}
}

// signPurpose is the portal link purpose forms.sign over svc: a person,
// checked by date of birth, fills in (if still a draft) and signs one
// response of theirs. Staff make, list and revoke its links through the
// portal's routes; svc decides who may.
func signPurpose(svc *formsvc.Service) (portal.Purpose, error) {
	shell := func(w http.ResponseWriter, status int, title string, main template.HTML) error {
		return portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: main})
	}
	pages, err := formsportal.New(svc, shell, portalweb.NotFound)
	if err != nil {
		return portal.Purpose{}, err
	}
	return portal.Purpose{
		Key: formsvc.LinkPurpose, Label: formsportal.Label, Verify: portal.VerifyBirthDate, Shows: phiguard.P3,
		Authorize: func(ctx context.Context, a authz.Actor, subjectID, refID string) error {
			return portalErr(svc.AuthorizeLink(ctx, a, subjectID, refID))
		},
		CheckRef: func(ctx context.Context, a authz.Actor, subjectID, refID string) error {
			return portalErr(svc.CheckLinkRef(ctx, a, subjectID, refID))
		},
		Policy: portalweb.Policy{RatePerMinutePerIP: formsportal.RatePerMinutePerIP},
		Serve: func(w http.ResponseWriter, r *http.Request, o portal.Opened) {
			pages.Serve(w, r, formsportal.Opened{
				Link: formsvc.Link{ID: o.Link.ID, TenantID: o.Link.TenantID, SubjectID: o.Link.SubjectID, RefID: o.Link.RefID,
					BirthDateChecked: o.Session != ""},
				CSRF: o.CSRF,
				Complete: func(ctx context.Context, write func(tx pgx.Tx) error) error {
					err := o.Complete(ctx, write)
					if err == portal.ErrLinkRefused {
						return formsvc.ErrLinkClosed
					}
					return err
				},
			})
		},
	}, nil
}

// portalErr maps a forms refusal to the portal's own error values, which
// the portal compares by identity.
func portalErr(err error) error {
	if err == nil {
		return nil
	}
	switch phiguard.ClientOf(err).Code {
	case phiguard.ErrForbidden:
		return portal.ErrForbidden
	case phiguard.ErrNotFound:
		return portal.ErrMissing
	case phiguard.ErrInvalid:
		return portal.ErrBadRequest
	default:
		return portal.ErrInternal
	}
}
