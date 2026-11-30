package property

import (
	"context"
	"errors"
	"slices"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custsvc"
	propertym "newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/wire/wireutil"
)

// peopleJob is the system job the property module reads and erases its
// residents' customer records as.
var peopleJob = authz.SystemJob{Name: "property"}

// people is propsvc.People over the customers module: a resident is a
// customer record (plan v2, property step 6).
type people struct{ c *custsvc.Service }

// peopleOf is the build's People: the customers service the customers
// module published, or nil without one.
func peopleOf(c *module.Context) propsvc.People {
	svc, ok := module.Get[*custsvc.Service](c, wireutil.ServiceCustomers)
	if !ok || svc == nil {
		return nil
	}
	return People(svc)
}

// People is propsvc.People over svc, for the synthetic seed.
func People(svc *custsvc.Service) propsvc.People { return people{c: svc} }

func channels(r propertym.Resident) []custapi.Channel {
	var out []custapi.Channel
	if r.EmailOK {
		out = append(out, custapi.ChannelEmail)
	}
	if r.SMSOK {
		out = append(out, custapi.ChannelSMS)
	}
	return out
}

func (p people) Add(ctx context.Context, a authz.Actor, r propertym.Resident) (string, error) {
	return p.c.CreateCustomer(ctx, a.TenantID, a, customers.Customer{
		LegalName: strings.TrimSpace(r.FirstName + " " + r.LastName), GivenName: r.FirstName, FamilyName: r.LastName,
		Email: r.Email, Phone: r.Phone, ContactPrefs: customers.ContactPrefs{Channels: channels(r)}, Synthetic: true,
	})
}

func (p people) Change(ctx context.Context, a authz.Actor, r propertym.Resident) error {
	c, err := p.c.GetCustomer(ctx, a.TenantID, a, r.ID)
	if err != nil {
		return err
	}
	c.LegalName, c.GivenName, c.FamilyName = strings.TrimSpace(r.FirstName+" "+r.LastName), r.FirstName, r.LastName
	c.Email, c.Phone, c.ContactPrefs.Channels = r.Email, r.Phone, channels(r)
	return p.c.UpdateDetails(ctx, a.TenantID, a, c)
}

func (p people) Read(ctx context.Context, a authz.Actor, r *propertym.Resident) error {
	c, err := p.c.GetCustomer(ctx, a.TenantID, a, r.ID)
	if err != nil {
		return err
	}
	r.FirstName, r.LastName = names(c.GivenName, c.FamilyName, c.LegalName)
	r.Email, r.Phone = c.Email, c.Phone
	r.EmailOK = slices.Contains(c.ContactPrefs.Channels, custapi.ChannelEmail)
	r.SMSOK = slices.Contains(c.ContactPrefs.Channels, custapi.ChannelSMS)
	return nil
}

func (p people) ReadForJob(ctx context.Context, tenantID string, r *propertym.Resident) error {
	d, err := p.c.GetDetailsForJob(ctx, peopleJob, tenantID, r.ID)
	if err != nil {
		return err
	}
	r.FirstName, r.LastName = names(d.GivenName, d.FamilyName, d.LegalName)
	// Only an address the resident agreed to is given to a job.
	if addr, err := p.c.ContactAddress(ctx, peopleJob, tenantID, r.ID, custapi.ChannelEmail); err == nil {
		r.Email, r.EmailOK = addr, true
	}
	if addr, err := p.c.ContactAddress(ctx, peopleJob, tenantID, r.ID, custapi.ChannelSMS); err == nil {
		r.Phone, r.SMSOK = addr, true
	}
	return nil
}

func (p people) Erase(ctx context.Context, tenantID, id string) error {
	err := p.c.Erase(ctx, peopleJob, tenantID, id)
	if errors.Is(err, custapi.ErrNotFound) {
		return nil // erased before, or never made: nothing left to erase
	}
	return err
}

// names splits a customer's name into the resident's first and last:
// the given and family names when the record has them, else the legal
// name at its last space.
func names(given, family, legal string) (string, string) {
	if given != "" && family != "" {
		return given, family
	}
	legal = strings.TrimSpace(legal)
	if i := strings.LastIndex(legal, " "); i > 0 {
		return legal[:i], legal[i+1:]
	}
	return legal, legal
}
