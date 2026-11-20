// Package fakech is a local, in-memory fake clearinghouse for development and
// tests. It makes no network call and writes no file. Everything it returns
// is synthetic and deterministic for a given clock and sequence of calls.
//
// On Submit it reads the 837's envelope (a file it cannot read is refused
// with the x12 error and nothing is queued), then checks each transaction set:
// it must be an 837 of version 005010X222A1 with at least one claim whose
// line charges add up to the claim total and whose billing and rendering NPIs
// pass their check digit. It queues:
//
//   - a 999 accepting or rejecting each set (AK9 A, P or R);
//   - a 277CA: category A2 for each claim of an accepted set, A7 for each
//     claim of a rejected set;
//   - an 835 for the accepted claims, by a fixed rule: each line is paid
//     PayPercent of its charge (rounded down to the cent) and the rest is
//     patient responsibility, group PR reason 1; a line whose procedure code
//     equals DenyCode is paid nothing, group CO reason 50, and a claim whose
//     lines are all denied is reported with CLP02 "4".
package fakech

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/ack"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/x12"
	"newmill-platform/internal/modules/claims/x835"
	"newmill-platform/internal/modules/claims/x837"
)

var _ clearinghouse.Provider = (*Fake)(nil)

// Options configure a Fake. The zero value pays 80% and denies nothing.
type Options struct {
	// Now is the clock for the returned files' dates; nil uses a fixed
	// instant, 2026-01-01 00:00 UTC, so output stays deterministic.
	Now func() time.Time
	// PayPercent is the share of each line's charge the payer pays, 0-100;
	// zero means 80.
	PayPercent int
	// DenyCode is a procedure code whose lines are denied; empty denies none.
	DenyCode string
}

// ID is the fake's own identifier on the files it writes.
const ID = "SYNTHFAKECH"

// Fake is the in-memory clearinghouse. Use New.
type Fake struct {
	opts Options

	mu      sync.Mutex
	seq     int
	acks    map[string][]clearinghouse.File
	remits  map[string][]clearinghouse.File
	payerNo int
}

// New returns an empty Fake.
func New(opts Options) *Fake {
	if opts.PayPercent <= 0 || opts.PayPercent > 100 {
		opts.PayPercent = 80
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	}
	return &Fake{opts: opts, acks: map[string][]clearinghouse.File{}, remits: map[string][]clearinghouse.File{}}
}

type line struct {
	code      string
	modifiers []string
	charge    int64
	units     int
	date      string
}

type claim struct {
	pcn    string
	total  int64
	lines  []line
	billNM string
	billID string
}

type set struct {
	control string
	ok      bool
	payer   string
	payerID string
	claims  []claim
}

// Submit implements clearinghouse.Provider.
func (f *Fake) Submit(ctx context.Context, tenantID string, batch []byte) (string, error) {
	if !ids.IsUUID(tenantID) {
		return "", clearinghouse.ErrInvalidTenant
	}
	ic, err := x12.Parse(batch)
	if err != nil {
		return "", err
	}
	var sets []set
	var groupControl string
	for _, g := range ic.Groups {
		groupControl = g.Control()
		for _, s := range g.Sets {
			sets = append(sets, readSet(ic, g, s))
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	n := f.seq
	sub := fmt.Sprintf("SYNTHSUB%06d", n)
	now := f.opts.Now().UTC()

	a999, err := f.write999(n, now, groupControl, sets)
	if err != nil {
		return "", err
	}
	a277, err := f.write277(n, now, sets)
	if err != nil {
		return "", err
	}
	f.acks[tenantID] = append(f.acks[tenantID],
		clearinghouse.File{SubmissionID: sub, Kind: clearinghouse.Kind999, Data: a999},
		clearinghouse.File{SubmissionID: sub, Kind: clearinghouse.Kind277CA, Data: a277})
	if r, ok, err := f.write835(n, now, sets); err != nil {
		return "", err
	} else if ok {
		f.remits[tenantID] = append(f.remits[tenantID], clearinghouse.File{SubmissionID: sub, Kind: clearinghouse.Kind835, Data: r})
	}
	return sub, nil
}

// Acknowledgements implements clearinghouse.Provider.
func (f *Fake) Acknowledgements(ctx context.Context, tenantID string) ([]clearinghouse.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.acks[tenantID]
	delete(f.acks, tenantID)
	return out, nil
}

// Remittances implements clearinghouse.Provider.
func (f *Fake) Remittances(ctx context.Context, tenantID string) ([]clearinghouse.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.remits[tenantID]
	delete(f.remits, tenantID)
	return out, nil
}

// readSet reads what the fake needs from one 837 set and decides whether it
// is accepted.
func readSet(ic *x12.Interchange, g x12.Group, s x12.Set) set {
	out := set{control: s.Control(), ok: g.FunctionalID() == "HC" && g.Version() == x837.Version &&
		s.ID() == "837" && s.ST.El(3) == x837.Version}
	var cur *claim
	var billNM, billID string
	for _, seg := range s.Body {
		switch seg.ID() {
		case "NM1":
			switch seg.El(1) {
			case "85":
				billNM, billID = seg.El(3), seg.El(9)
				if !claims.ValidNPI(billID) {
					out.ok = false
				}
			case "82":
				if !claims.ValidNPI(seg.El(9)) {
					out.ok = false
				}
			case "PR":
				out.payer, out.payerID = seg.El(3), seg.El(9)
			}
		case "CLM":
			total, ok := x12.ParseCents(seg.El(2))
			if !ok || seg.El(1) == "" {
				out.ok = false
			}
			out.claims = append(out.claims, claim{pcn: seg.El(1), total: total, billNM: billNM, billID: billID})
			cur = &out.claims[len(out.claims)-1]
		case "SV1":
			if cur == nil {
				out.ok = false
				continue
			}
			comp := ic.Components(seg.El(1))
			charge, ok := x12.ParseCents(seg.El(2))
			units, err := strconv.Atoi(seg.El(4))
			if len(comp) < 2 || !ok || err != nil {
				out.ok = false
				continue
			}
			cur.lines = append(cur.lines, line{code: comp[1], modifiers: comp[2:], charge: charge, units: units})
		case "DTP":
			if cur != nil && len(cur.lines) > 0 && seg.El(1) == "472" {
				cur.lines[len(cur.lines)-1].date = seg.El(3)
			}
		}
	}
	if len(out.claims) == 0 {
		out.ok = false
	}
	for _, c := range out.claims {
		var sum int64
		for _, l := range c.lines {
			sum += l.charge
		}
		if len(c.lines) == 0 || sum != c.total {
			out.ok = false
		}
	}
	return out
}

func (f *Fake) envelope(n int, now time.Time, fid, version string) x12.Envelope {
	return x12.Envelope{
		Separators: x12.DefaultSeparators, SenderQualifier: "ZZ", SenderID: ID,
		ReceiverQualifier: "ZZ", ReceiverID: "SYNTHCLINIC", AppSenderCode: ID, AppReceiverCode: "SYNTHCLINIC",
		FunctionalID: fid, Version: version, InterchangeControl: n, GroupControl: n, At: now,
	}
}

func (f *Fake) write999(n int, now time.Time, groupControl string, sets []set) ([]byte, error) {
	w, err := x12.NewWriter(f.envelope(n, now, "FA", ack.Version999))
	if err != nil {
		return nil, err
	}
	w.Begin("999", 1)
	w.Seg("AK1", "HC", groupControl, x837.Version)
	accepted := 0
	for _, s := range sets {
		w.Seg("AK2", "837", s.control, x837.Version)
		if s.ok {
			accepted++
			w.Seg("IK5", "A")
		} else {
			w.Seg("IK5", "R", "5")
		}
	}
	code := "P"
	switch accepted {
	case len(sets):
		code = "A"
	case 0:
		code = "R"
	}
	w.Seg("AK9", code, strconv.Itoa(len(sets)), strconv.Itoa(len(sets)), strconv.Itoa(accepted))
	w.End()
	return w.Finish()
}

func (f *Fake) write277(n int, now time.Time, sets []set) ([]byte, error) {
	w, err := x12.NewWriter(f.envelope(n, now, "HN", ack.Version277CA))
	if err != nil {
		return nil, err
	}
	date := now.Format("20060102")
	w.Begin("277", 1)
	w.Seg("BHT", "0085", "08", fmt.Sprintf("SYNTH%06d", n), date, now.Format("1504"), "TH")
	w.Seg("HL", "1", "", "20", "1")
	w.Seg("NM1", "AY", "2", "SYNTH FAKE CLEARINGHOUSE", "", "", "", "", "46", ID)
	w.Seg("HL", "2", "1", "21", "1")
	w.Seg("NM1", "41", "2", "SYNTH SUBMITTER", "", "", "", "", "46", "SYNTHCLINIC")
	w.Seg("HL", "3", "2", "19", "1")
	w.Seg("NM1", "85", "2", "SYNTH BILLING PROVIDER")
	hl := 3
	for _, s := range sets {
		for _, c := range s.claims {
			hl++
			w.Seg("HL", strconv.Itoa(hl), "3", "PT")
			w.Seg("TRN", "2", c.pcn)
			if s.ok {
				w.Seg("STC", w.Comp("A2", "20"), date, "WQ", x12.FormatCents(c.total))
			} else {
				w.Seg("STC", w.Comp("A7", "562"), date, "U", x12.FormatCents(c.total))
			}
		}
	}
	w.End()
	return w.Finish()
}

func (f *Fake) write835(n int, now time.Time, sets []set) ([]byte, bool, error) {
	var accepted []set
	for _, s := range sets {
		if s.ok {
			accepted = append(accepted, s)
		}
	}
	if len(accepted) == 0 {
		return nil, false, nil
	}
	w, err := x12.NewWriter(f.envelope(n, now, "HP", x835.Version))
	if err != nil {
		return nil, false, err
	}
	date := now.Format("20060102")
	for i, s := range accepted {
		w.Begin("835", i+1)
		var paidTotal int64
		type lineOut struct {
			l          line
			paid, resp int64
			denied     bool
		}
		type claimOut struct {
			c          claim
			lines      []lineOut
			paid, resp int64
			allDenied  bool
		}
		var cs []claimOut
		for _, c := range s.claims {
			co := claimOut{c: c, allDenied: true}
			for _, l := range c.lines {
				lo := lineOut{l: l}
				if f.opts.DenyCode != "" && l.code == f.opts.DenyCode {
					lo.denied = true
				} else {
					lo.paid = l.charge * int64(f.opts.PayPercent) / 100
					lo.resp = l.charge - lo.paid
					co.allDenied = false
				}
				co.paid += lo.paid
				co.resp += lo.resp
				co.lines = append(co.lines, lo)
			}
			paidTotal += co.paid
			cs = append(cs, co)
		}
		w.Seg("BPR", "I", x12.FormatCents(paidTotal), "C", "NON", "", "", "", "", "", "", "", "", "", "", "", date)
		w.Seg("TRN", "1", fmt.Sprintf("SYNTHTRN%06d%02d", n, i+1), "1"+ID[:9])
		w.Seg("N1", "PR", s.payer, "XV", s.payerID)
		if len(s.claims) > 0 {
			w.Seg("N1", "PE", s.claims[0].billNM, "XX", s.claims[0].billID)
		}
		w.Seg("LX", "1")
		for _, co := range cs {
			f.payerNo++
			status := "1"
			if co.allDenied {
				status = "4"
			}
			w.Seg("CLP", co.c.pcn, status, x12.FormatCents(co.c.total), x12.FormatCents(co.paid),
				x12.FormatCents(co.resp), "12", fmt.Sprintf("SYNTHPCN%06d", f.payerNo))
			for j, lo := range co.lines {
				w.Seg("SVC", w.Comp(append([]string{"HC", lo.l.code}, lo.l.modifiers...)...),
					x12.FormatCents(lo.l.charge), x12.FormatCents(lo.paid), "", strconv.Itoa(lo.l.units))
				if lo.l.date != "" {
					w.Seg("DTM", "472", lo.l.date)
				}
				if lo.denied {
					w.Seg("CAS", "CO", "50", x12.FormatCents(lo.l.charge))
				} else if lo.resp > 0 {
					w.Seg("CAS", "PR", "1", x12.FormatCents(lo.resp))
				}
				w.Seg("REF", "6R", strconv.Itoa(j+1))
			}
		}
		w.End()
	}
	out, err := w.Finish()
	return out, err == nil, err
}
