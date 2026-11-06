// Package schedfixtures makes invented appointment days for tests and demos.
// Every appointment is fake, carries Synthetic = true, and refers to clients
// only by the uuid of their client record. It imports no clientrecord package.
package schedfixtures

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"time"

	"newmill-platform/internal/modules/scheduling"
)

// HeaderLine marks any output of this package as invented data.
const HeaderLine = "SYNTHETIC DATA - invented, no real person"

// fixedTypeID is the synthetic appointment type every fixture uses.
const fixedTypeID = "7b1e4c2a-6d3f-4a8b-9c5e-2f1a3d7b9c0e"

// slots are the start hours on the fixture day, skipping 12:00.
var slots = []int{9, 10, 11, 13, 14, 15, 16}

// statuses cycles through all six statuses, so six or more appointments cover
// every one of them.
var statuses = []scheduling.Status{
	scheduling.Booked,
	scheduling.Confirmed,
	scheduling.Attended,
	scheduling.Cancelled,
	scheduling.LateCancelled,
	scheduling.NoShow,
}

// Day returns invented appointments for one clinician on day's date. The same
// seed, tenant, clinician, day and client refs always give the same list.
// Appointments are 50 minutes long, start on the hour from 09:00 to 16:00 UTC,
// skip 12:00, and take at most seven client refs in order. Fewer client refs
// give fewer appointments.
func Day(seed int64, tenantID, clinicianID string, day time.Time, clientRefs []string) []scheduling.Appointment {
	n := len(slots)
	if len(clientRefs) < n {
		n = len(clientRefs)
	}
	if n <= 0 {
		return nil
	}

	appointments := make([]scheduling.Appointment, 0, n)
	for i := 0; i < n; i++ {
		start := time.Date(day.Year(), day.Month(), day.Day(), slots[i], 0, 0, 0, time.UTC)
		end := start.Add(50 * time.Minute)
		appointments = append(appointments, scheduling.Appointment{
			ID:          uuidFromSeed(seed, i),
			TenantID:    tenantID,
			ClinicianID: clinicianID,
			ClientRef:   clientRefs[i],
			TypeID:      fixedTypeID,
			RoomID:      "",
			SeriesID:    "",
			Start:       start,
			End:         end,
			Status:      statuses[i%len(statuses)],
			Synthetic:   true,
			CreatedAt:   start,
			UpdatedAt:   start,
		})
	}
	return appointments
}

// uuidFromSeed derives one UUID version 4 string from seed and index with
// SHA-256, so runs repeat. The version and variant bits are set by hand per
// RFC 9562; the hex layout is 8-4-4-4-12.
func uuidFromSeed(seed int64, index int) string {
	sum := sha256.Sum256([]byte("SYNTH SCHEDFIXTURES " + strconv.FormatInt(seed, 10) +
		" " + strconv.Itoa(index)))
	b := sum[:16]
	b[6] = b[6]&0x0F | 0x40 // version 4
	b[8] = b[8]&0x3F | 0x80 // variant 1 (RFC 9562)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
