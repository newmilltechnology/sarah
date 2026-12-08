package swim

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"net/http"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/portal/portalweb"
	sw "newmill-platform/internal/modules/swim"
	portalw "newmill-platform/internal/wire/portal"
)

// PortalPrefix is where a guardian's "My swimmers" page sits in the
// customer portal.
const PortalPrefix = "/portal/account/swim/"

// portalJob reads a swimmer's name for the guardian's page, audited as
// the swim module.
var portalJob = authz.SystemJob{Name: "swim.portal"}

// reporter is what the page asks of the swim service.
type reporter interface {
	GuardianReport(ctx context.Context, tenantID, guardianID string) ([]sw.Progress, error)
}

// namer gives a swimmer's first name for the page.
type namer func(ctx context.Context, tenantID, customerID string) string

// providePortal hands the portal swim's part of the customer portal: the
// signed-in guardian's "My swimmers" page. The portal calls it when its
// listener is on and the build has a customer portal.
func providePortal(c *module.Context, svc reporter, cust *custsvc.Service) error {
	name := func(ctx context.Context, tenantID, id string) string {
		d, err := cust.GetDetailsForJob(ctx, portalJob, tenantID, id)
		if err != nil {
			return "Swimmer"
		}
		if d.GivenName != "" {
			return d.GivenName
		}
		return d.LegalName
	}
	return portalw.Provide(c, portalw.ServicePagesSwim, func(_ context.Context, _ *module.Context, in portalw.PagesIn) (portalw.PagesOut, error) {
		if in.Customer == nil {
			return portalw.PagesOut{}, nil
		}
		if err := AccountPages(in.Customer, svc, name); err != nil {
			return portalw.PagesOut{}, errors.New("swim pages")
		}
		return portalw.PagesOut{}, nil
	})
}

// AccountPages adds the "My swimmers" page to the customer portal p: each
// swimmer the signed-in customer is a guardian of, with their level, each
// skill's latest mark and whether they are ready to move up. The guardian
// sees no staff names. The swim service audits the read.
func AccountPages(p *customerweb.Portal, svc reporter, name namer) error {
	if p == nil || svc == nil || name == nil {
		return errors.New("swim: customer portal, service and names are required")
	}
	return p.Handle("GET "+PortalPrefix+"swimmers", func(w http.ResponseWriter, r *http.Request, who customerweb.Customer) {
		list, err := svc.GuardianReport(r.Context(), who.TenantID, who.CustomerID)
		if err != nil {
			portalweb.NotFound(w)
			return
		}
		view := make([]swimmerView, 0, len(list))
		for _, pr := range list {
			view = append(view, swimmerView{Name: name(r.Context(), who.TenantID, pr.Swimmer.CustomerID), Progress: pr})
		}
		var b bytes.Buffer
		if err := swimmersPage.Execute(&b, view); err != nil {
			portalweb.NotFound(w)
			return
		}
		_ = portalweb.RenderShell(w, portalweb.ShellPage{Title: "My swimmers", Main: template.HTML(b.String())})
	})
}

type swimmerView struct {
	Name string
	sw.Progress
}

var swimmersPage = template.Must(template.New("swimmers").Parse(`<h1>My swimmers</h1>
{{range .}}<section class="swimmer">
  <h2>{{.Name}}</h2>
  <p>Level: <b>{{.LevelName}}</b>{{if .Ready}} · ready to move up{{if .NextLevel}} to {{.NextLevel}}{{end}}{{end}}</p>
  <table><thead><tr><th>Skill</th><th>Latest</th></tr></thead><tbody>
  {{range .Skills}}<tr><td>{{.Name}}</td><td>{{if .Mark}}{{.Mark}}{{else}}not yet{{end}}</td></tr>{{end}}
  </tbody></table>
</section>{{else}}<p>No swimmers are linked to your account. Ask the swim school to add you as a guardian.</p>{{end}}
<p><a href="/portal/account/">Back to my account</a></p>`))
