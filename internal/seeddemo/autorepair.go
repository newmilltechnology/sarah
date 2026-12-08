//go:build !assembly || a_autorepair

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/inspections"
	"newmill-platform/internal/modules/parts"
	"newmill-platform/internal/modules/vehicles"
)

// AutoRepair makes one synthetic auto repair shop over pool (the auto
// repair build's migrations already applied): its admin, a technician and
// a service advisor (the front desk), eight customers, three of their
// vehicles with odometer readings, history and services due, two
// inspections (one with declined and deferred work to offer again), and a
// parts shelf with its stock movements, one part at its reorder point. It
// is not HIPAA-covered. It returns the shop's id and the text of its
// logins, which holds passwords and TOTP secrets: write it only to a file
// the caller creates, never to a log.
func AutoRepair(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Auto Repair",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleTechnician, "SYNTH Technician"}, {authz.RoleFrontDesk, "SYNTH Service Advisor"}},
		vehicles.Spec(), inspections.Spec(), parts.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	v, in, p := vehicles.ModuleName, inspections.ModuleName, parts.ModuleName

	// Vehicles: a VIN is synthetic too (SYNTH and twelve digits).
	sedan := w.add(v, "vehicle", "", fields{"owner": b.clients[0], "year": "2018", "make": "SYNTH Motors", "model": "SYNTH Sedan",
		"plate": "SYNTH01", "vin": "SYNTH000000000001", "colour": "Blue", "unit": "km"})
	w.add(v, "reading", sedan.ID, fields{"on": day(now, -200), "reading": "82000", "source": "Check-in"})
	w.add(v, "reading", sedan.ID, fields{"on": day(now, -10), "reading": "91000", "source": "Check-in"})
	w.add(v, "history", sedan.ID, fields{"on": day(now, -200), "work": "SYNTH: oil and filter change", "odometer": "82000"})
	w.add(v, "due", sedan.ID, fields{"what": "SYNTH: oil and filter change", "due_on": day(now, 10), "due_at": "92000"})
	pickup := w.add(v, "vehicle", "", fields{"owner": b.clients[1], "year": "2015", "make": "SYNTH Trucks", "model": "SYNTH Pickup",
		"plate": "SYNTH02", "vin": "SYNTH000000000002", "unit": "mi"})
	w.add(v, "reading", pickup.ID, fields{"on": day(now, 0), "reading": "120500", "source": "Check-in"})
	w.add(v, "history", pickup.ID, fields{"on": day(now, -400), "work": "SYNTH: timing belt", "where": "SYNTH Other Garage", "odometer": "108000"})
	w.add(v, "due", pickup.ID, fields{"what": "SYNTH: brake fluid flush", "due_on": day(now, -5)})
	hatch := w.add(v, "vehicle", "", fields{"owner": b.clients[2], "year": "2021", "make": "SYNTH Motors", "model": "SYNTH Hatch",
		"plate": "SYNTH03", "unit": "km"})
	w.add(v, "due", hatch.ID, fields{"what": "SYNTH: tire rotation", "due_at": "40000"})

	// Inspections: last week's, reviewed with the customer; today's, open.
	full := w.add(in, "inspection", "", fields{"vehicle": sedan.ID, "on": day(now, -10), "odometer": "91000", "form": "Full inspection",
		"repair_order": "SYNTH-RO-1001", "summary": "SYNTH: front brakes near their limit; the rest is in good shape."})
	for _, it := range []fields{
		{"area": "Brakes", "name": "SYNTH: front brake pads", "rating": inspections.Attention, "measure": "3 mm",
			"recommend": "SYNTH: replace the front pads and resurface the rotors", "estimate": "289.00", "decision": "Deferred",
			"follow_up": day(now, 20)},
		{"area": "Tires and wheels", "name": "SYNTH: tread depth", "rating": inspections.Watch, "measure": "4/32 in",
			"recommend": "SYNTH: replace the tires within three months", "estimate": "640.00", "decision": "Declined"},
		{"area": "Battery and charging", "name": "SYNTH: battery test", "rating": inspections.Good, "measure": "12.6 V"},
	} {
		w.add(in, "item", full.ID, it)
	}
	w.move(in, full, "ready", "reviewed")
	today := w.add(in, "inspection", "", fields{"vehicle": pickup.ID, "on": day(now, 0), "odometer": "120500", "form": "Courtesy check",
		"repair_order": "SYNTH-RO-1002"})
	w.add(in, "item", today.ID, fields{"area": "Fluids", "name": "SYNTH: brake fluid", "rating": inspections.Attention,
		"recommend": "SYNTH: flush the brake fluid", "estimate": "129.00"})

	// Parts: the shelf and how stock moved.
	for _, s := range []struct {
		part  fields
		moves []fields
	}{
		{fields{"number": "SYNTH-OF-100", "description": "SYNTH oil filter", "brand": "SYNTH Parts Co", "category": "Filters", "bin": "A1",
			"unit": "each", "cost": "4.50", "price": "9.99", "taxable": "yes", "reorder_at": "5", "reorder_qty": "20", "supplier": "SYNTH Supply"},
			[]fields{
				{"on": day(now, -30), "kind": parts.Received, "qty": "12", "ref": "SYNTH-PO-1", "unit_cost": "4.50"},
				{"on": day(now, -10), "kind": parts.UsedOnJob, "qty": "-8", "ref": "SYNTH-RO-1001"},
			}},
		{fields{"number": "SYNTH-BP-200", "description": "SYNTH front brake pads", "brand": "SYNTH Parts Co", "category": "Brakes", "bin": "B2",
			"unit": "set", "cost": "28.00", "price": "64.99", "taxable": "yes", "reorder_at": "2", "reorder_qty": "4", "supplier": "SYNTH Supply"},
			[]fields{
				{"on": day(now, -20), "kind": parts.Received, "qty": "6", "ref": "SYNTH-PO-2", "unit_cost": "28.00"},
				{"on": day(now, -3), "kind": parts.UsedOnJob, "qty": "-1", "ref": "SYNTH-RO-0998"},
			}},
		{fields{"number": "SYNTH-5W30-Q", "description": "SYNTH 5W-30 motor oil", "brand": "SYNTH Oil", "category": "Fluids and chemicals",
			"bin": "C1", "unit": "quart", "cost": "5.25", "price": "9.49", "taxable": "yes", "reorder_at": "24", "reorder_qty": "48",
			"supplier": "SYNTH Supply"},
			[]fields{
				{"on": day(now, -30), "kind": parts.Received, "qty": "48", "ref": "SYNTH-PO-1", "unit_cost": "5.25"},
				{"on": day(now, -10), "kind": parts.UsedOnJob, "qty": "-10", "ref": "SYNTH-RO-1001"},
				{"on": day(now, -2), "kind": parts.Sold, "qty": "-2"},
			}},
		{fields{"number": "SYNTH-WB-22", "description": "SYNTH wiper blade, 22 in", "brand": "SYNTH Parts Co", "category": "Wipers and lighting",
			"bin": "D4", "unit": "each", "cost": "6.00", "price": "14.99", "taxable": "yes", "reorder_at": "4", "reorder_qty": "10"},
			[]fields{
				{"on": day(now, -45), "kind": parts.Received, "qty": "10", "ref": "SYNTH-PO-0", "unit_cost": "6.00"},
			}},
	} {
		part := w.add(p, "part", "", s.part)
		for _, mv := range s.moves {
			w.add(p, "move", part.ID, mv)
		}
	}
	return b.done(ctx, pool, w, "auto repair shop")
}
