//go:build !assembly || a_trades

package seeddemo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/equipment"
)

// Trades makes one synthetic trades business over pool (the trades
// build's migrations already applied): its admin, a technician and the
// office, eight customers, and the equipment at four of their homes with
// its service history: a furnace due for its yearly service, a heat pump
// past due, an air conditioner whose warranty ends soon and a water
// heater just repaired. It is not HIPAA-covered. It returns the
// business's id and the text of its logins, which holds passwords and
// TOTP secrets: write it only to a file the caller creates, never to a
// log.
func Trades(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, now time.Time) (string, string, error) {
	b, err := liteBusiness(ctx, pool, fieldKey, now, "SYNTH Trades Company",
		[]seat{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleMaintenanceTech, "SYNTH Technician"}, {authz.RoleFrontDesk, "SYNTH Office"}},
		equipment.Spec())
	if err != nil {
		return "", "", err
	}
	w := b.writer(ctx)
	m := equipment.ModuleName
	for _, u := range []struct {
		unit    fields
		service fields
	}{
		{fields{"customer": b.clients[0], "type": "Furnace", "make": "SYNTH Heatco", "model": "SYNTH F-80", "serial": "SYNTH-F80-0001",
			"site": "Basement", "installed": day(now, -730), "warranty": day(now, 2920), "every": "12"},
			fields{"on": day(now, -340), "type": "Maintenance", "work": "SYNTH: yearly tune-up; filter replaced; burners cleaned.",
				"job": "SYNTH-J-1001", "tech": "SYNTH Technician", "next": day(now, 25)}},
		{fields{"customer": b.clients[1], "type": "Air conditioner", "make": "SYNTH Coolair", "model": "SYNTH AC-3", "serial": "SYNTH-AC3-0002",
			"site": "Side yard", "installed": day(now, -1000), "warranty": day(now, 60), "every": "12"},
			fields{"on": day(now, -200), "type": "Maintenance", "work": "SYNTH: coil cleaned; refrigerant checked.",
				"job": "SYNTH-J-1002", "tech": "SYNTH Technician", "next": day(now, 165)}},
		{fields{"customer": b.clients[2], "type": "Water heater", "make": "SYNTH Hotflow", "model": "SYNTH WH-50", "serial": "SYNTH-WH50-0003",
			"site": "Garage", "installed": day(now, -3000), "warranty": day(now, -1000)},
			fields{"on": day(now, -15), "type": "Repair", "work": "SYNTH: anode rod replaced; tank flushed.",
				"job": "SYNTH-J-1003", "tech": "SYNTH Technician"}},
		{fields{"customer": b.clients[3], "type": "Heat pump", "make": "SYNTH Heatco", "model": "SYNTH HP-2", "serial": "SYNTH-HP2-0004",
			"site": "Back of the house", "installed": day(now, -400), "warranty": day(now, 3250), "every": "6"},
			fields{"on": day(now, -200), "type": "Maintenance", "work": "SYNTH: filters and defrost cycle checked.",
				"job": "SYNTH-J-1004", "tech": "SYNTH Technician", "next": day(now, -20)}},
	} {
		unit := w.add(m, "unit", "", u.unit)
		w.add(m, "service", unit.ID, u.service)
	}
	return b.done(ctx, pool, w, "trades business")
}
