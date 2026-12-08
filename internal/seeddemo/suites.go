//go:build !assembly || a_allied || a_medspa || a_homecare || a_vet || a_accounting || a_law || a_trades || a_petcare || a_fitness || a_autorepair || a_nonprofit

package seeddemo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/modules/customers/custfixtures"
	"newmill-platform/internal/modules/customers/custpg"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kitpg"
)

// The suites' seeds (suites build, 2026-12-07): each makes one synthetic
// business of its suite, its logins, its customers and sample records in
// the suite's own record modules, every record through the record kit's
// service so it is checked by the module's rules and audited.

// suiteClients is how many customers a Lite suite's seed makes.
const suiteClients = 8

// kit is the record services a seed writes through, each over a store that
// marks every row synthetic.
type kit struct {
	svcs map[string]*recordkit.Service
	// reads is each record kind's may-read check, by "<module>.<kind>".
	reads map[string]func(ctx context.Context, a authz.Actor, id string) error
}

// newKit builds the record services of specs. A reference is checked as
// the running build checks it (internal/recordkit/kitwire): a customer by
// the customers service, another record by its own module's read check.
// now is the services' clock, and "today" in every rule is now's date in
// the server's own time zone (time.Local), as the running build has it
// while core.time_zone is unset, which setup never sets.
func newKit(pool *pgxpool.Pool, fieldKey []byte, clients *custsvc.Service, now time.Time, specs ...recordkit.Spec) (*kit, error) {
	k := &kit{svcs: map[string]*recordkit.Service{}, reads: map[string]func(context.Context, authz.Actor, string) error{}}
	refOK := func(ctx context.Context, a authz.Actor, typ, id string) error {
		if typ == custsvc.OwnerType {
			return clients.Exists(ctx, a.TenantID, a, id)
		}
		if read, ok := k.reads[typ]; ok {
			return read(ctx, a, id)
		}
		return errors.New("unknown reference")
	}
	for _, spec := range specs {
		store, err := kitpg.New(pool, spec.Module, true)
		if err != nil {
			return nil, errors.New(spec.Module + " store")
		}
		svc, err := recordkit.New(recordkit.Deps{Spec: spec, Store: store, Writer: audit.NewWriter(pgstore.New(pool)),
			FieldKey: fieldKey, RefOK: refOK, Now: func() time.Time { return now },
			Loc: func(context.Context, string) (*time.Location, error) { return time.Local, nil }})
		if err != nil {
			return nil, errors.New(spec.Module + " service")
		}
		k.svcs[spec.Module] = svc
		for _, kd := range spec.Kinds {
			k.reads[spec.Module+"."+kd.Name] = svc.OwnerMayRead(kd.Name)
		}
	}
	return k, nil
}

// add creates one record of mod's kind under parent ("" for none).
func (k *kit) add(ctx context.Context, a authz.Actor, mod, kind, parent string, fields map[string]string) (recordkit.Record, error) {
	svc, ok := k.svcs[mod]
	if !ok {
		return recordkit.Record{}, errors.New(mod + ": no service")
	}
	r, err := svc.Create(ctx, a, kind, parent, fields)
	if err != nil {
		return recordkit.Record{}, errors.New(mod + "." + kind + ": " + err.Error())
	}
	return r, nil
}

// move changes r's status through each of statuses in turn and returns the
// record as it ends.
func (k *kit) move(ctx context.Context, a authz.Actor, mod string, r recordkit.Record, statuses ...string) (recordkit.Record, error) {
	svc, ok := k.svcs[mod]
	if !ok {
		return recordkit.Record{}, errors.New(mod + ": no service")
	}
	for _, st := range statuses {
		next, err := svc.Move(ctx, a, r.ID, r.Version, st)
		if err != nil {
			return recordkit.Record{}, errors.New(mod + ": move to " + st + ": " + err.Error())
		}
		r = next
	}
	return r, nil
}

// business is a Lite suite's business as its seed made it.
type business struct {
	id      string
	people  []staff
	admin   authz.Actor
	clients []string
	names   []string // each customer's name, SYNTH like every other value
	kit     *kit
}

// liteBusiness makes a business named name that is not HIPAA-covered,
// one login per seat (the first an admin), suiteClients customers and the
// record services of specs.
func liteBusiness(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time, name string, seats []seat, specs ...recordkit.Spec) (*business, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, name, false, seats)
	if err != nil {
		return nil, err
	}
	store, err := custpg.New(pool)
	if err != nil {
		return nil, errors.New("customer store")
	}
	clients, err := custsvc.New(store, pgpolicy.New(pool), audit.NewWriter(pgstore.New(pool)))
	if err != nil {
		return nil, errors.New("customer service")
	}
	admin := authz.Actor{TenantID: id, UserID: people[0].id, Role: authz.RoleAdmin, MFAVerified: true}
	var ids, names []string
	for _, r := range custfixtures.Generate(now.Unix(), suiteClients, id) {
		c := synthClient(r)
		cid, err := clients.CreateCustomer(ctx, id, admin, c)
		if err != nil {
			return nil, errors.New("create customers")
		}
		ids, names = append(ids, cid), append(names, c.LegalName)
	}
	k, err := newKit(pool, fieldKey, clients, now, specs...)
	if err != nil {
		return nil, err
	}
	return &business{id: id, people: people, admin: admin, clients: ids, names: names, kit: k}, nil
}

// finish delivers the business's pending audit events, checks its chain and
// returns the text of its logins; kind names the business in that text.
func finish(ctx context.Context, pool *pgxpool.Pool, id, kind string, people []staff) (string, string, error) {
	relay := audit.NewRelay(pgstore.New(pool))
	for {
		n, err := relay.Run(ctx, id)
		if err != nil {
			return "", "", errors.New("audit relay")
		}
		if n == 0 {
			break
		}
	}
	chainOK, err := verifyChain(ctx, pool, id)
	if err != nil || !chainOK {
		return "", "", errors.New("audit chain check")
	}
	return id, credentialsText(kind, id, people), nil
}

// day is now's date in the server's time zone (the record services'
// "today") moved by offset days, as a record's date field.
func day(now time.Time, offset int) string {
	return now.In(time.Local).AddDate(0, 0, offset).Format("2006-01-02")
}

// fields is a record's input.
type fields = map[string]string

// recs writes a seed's records in order as one actor and keeps the first
// error, so a seed reads as a list: after an error every call does nothing
// and returns an empty record.
type recs struct {
	ctx context.Context
	k   *kit
	a   authz.Actor
	err error
}

func (w *recs) add(mod, kind, parent string, f fields) recordkit.Record {
	if w.err != nil {
		return recordkit.Record{}
	}
	r, err := w.k.add(w.ctx, w.a, mod, kind, parent, f)
	if err != nil {
		w.err = err
	}
	return r
}

func (w *recs) move(mod string, r recordkit.Record, statuses ...string) recordkit.Record {
	if w.err != nil {
		return recordkit.Record{}
	}
	r, err := w.k.move(w.ctx, w.a, mod, r, statuses...)
	if err != nil {
		w.err = err
	}
	return r
}

// writer is a recs for the business's admin.
func (b *business) writer(ctx context.Context) *recs { return &recs{ctx: ctx, k: b.kit, a: b.admin} }

// done ends a Lite suite's seed: w's first error, else finish.
func (b *business) done(ctx context.Context, pool *pgxpool.Pool, w *recs, kind string) (string, string, error) {
	if w.err != nil {
		return "", "", w.err
	}
	return finish(ctx, pool, b.id, kind, b.people)
}
