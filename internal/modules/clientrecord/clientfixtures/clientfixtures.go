// Package clientfixtures makes invented client records for tests and demos,
// following the project's Synthetic-Data Rule v1: every person, email and
// record created here is fake, every family name starts with "SYNTH", and
// every record carries Synthetic = true. There is no database. Postal codes
// and IP addresses are left out entirely because the rule marks safe values
// for both as unknown.
//
// HeaderLine must be the first line of any file this package writes, so a
// human opening a fixture dump sees at once that it holds no real person.
package clientfixtures

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
)

// HeaderLine marks any output of this package as invented data.
const HeaderLine = "SYNTHETIC DATA - invented, no real person"

// defaultTenantID is used when Generate is handed an empty tenant ID, so
// that no field of a generated Record is ever empty.
const defaultTenantID = "SYNTH-TENANT-0001"

// givenNames is the only place a given name is ever typed. All names here
// are invented for this package.
var givenNames = []string{
	"Amara",
	"Bede",
	"Cora",
	"Darian",
	"Elowen",
	"Faris",
	"Gwyn",
	"Hollis",
	"Ivo",
	"Kestrel",
	"Lorna",
	"Mirel",
	"Nox",
	"Oriana",
	"Pellan",
	"Quilla",
	"Rook",
	"Seren",
	"Torin",
	"Ulla",
	"Vireo",
	"Wren",
	"Ysolde",
	"Zeph",
}

// familyNames is the only place a family name is ever typed. Every entry
// starts with "SYNTH-" so a family name alone identifies the record as
// invented.
var familyNames = []string{
	"SYNTH-Alder",
	"SYNTH-Aspen",
	"SYNTH-Beech",
	"SYNTH-Birch",
	"SYNTH-Cedar",
	"SYNTH-Dogwood",
	"SYNTH-Elder",
	"SYNTH-Fir",
	"SYNTH-Hawthorn",
	"SYNTH-Ivy",
	"SYNTH-Larch",
	"SYNTH-Maple",
	"SYNTH-Nutmeg",
	"SYNTH-Olive",
	"SYNTH-Pine",
	"SYNTH-Quince",
	"SYNTH-Reed",
	"SYNTH-Sorrel",
	"SYNTH-Teak",
	"SYNTH-Umber",
	"SYNTH-Willow",
	"SYNTH-Yew",
}

// streetWords feeds the invented street names. These are place-like words,
// not people names.
var streetWords = []string{
	"Beacon",
	"Copper",
	"Delta",
	"Ember",
	"Granite",
	"Harbor",
	"Ironwood",
	"Junction",
	"Kiln",
	"Lantern",
	"Meadow",
	"Nimbus",
	"Orchard",
	"Palladium",
	"Quarry",
	"Saffron",
	"Trellis",
	"Vessel",
	"Wander",
	"Zinc",
}

// statuses cycles through these in order for consecutive records.
var statuses = []string{"active", "discharged", "archived"}

// Record is one invented client record. A plain struct on purpose: this
// package holds no database code and imports no other module packages.
// Postal code and IP address fields are deliberately absent; the
// Synthetic-Data Rule marks safe values for both as unknown.
type Record struct {
	ID            string
	TenantID      string
	LegalName     string
	PreferredName string
	DateOfBirth   time.Time
	Phone         string
	Email         string
	AddressLine1  string
	City          string
	Region        string
	Status        string
	Synthetic     bool
}

// Generate makes n invented records for tenantID, deterministically from
// seed: the same seed, n and tenantID always give the same records. IDs are
// hand-written UUID version 4 strings derived from the seed with SHA-256 so
// that runs repeat; every other choice comes from math/rand seeded with it.
func Generate(seed int64, n int, tenantID string) []Record {
	if n <= 0 {
		return nil
	}
	if tenantID == "" {
		tenantID = defaultTenantID
	}
	r := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9E3779B97F4A7C15))
	recs := make([]Record, 0, n)
	for i := 0; i < n; i++ {
		given := givenNames[r.IntN(len(givenNames))]
		family := familyNames[r.IntN(len(familyNames))]
		recs = append(recs, Record{
			ID:            uuidFromSeed(seed, i),
			TenantID:      tenantID,
			LegalName:     given + " " + family,
			PreferredName: given,

			// A date of birth between 1940 and 2005, day capped at 28
			// so every combination is a real calendar day.
			DateOfBirth: time.Date(1940+r.IntN(66), time.Month(1+r.IntN(12)), 1+r.IntN(28),
				0, 0, 0, 0, time.UTC),
			Phone: fmt.Sprintf("+1-555-555-%04d", 100+r.IntN(100)),
			Email: strings.ToLower(given) + "." + strconv.Itoa(i) + "@example.com",
			AddressLine1: fmt.Sprintf("%d SYNTH %s Street",
				100+r.IntN(9900), streetWords[r.IntN(len(streetWords))]),
			City:      "SYNTH City",
			Region:    "SYNTH",
			Status:    statuses[i%len(statuses)],
			Synthetic: true,
		})
	}
	return recs
}

// uuidFromSeed derives one UUID version 4 string from seed and index with
// SHA-256, so runs repeat. The version and variant bits are set by hand per
// RFC 9562; the hex layout is 8-4-4-4-12.
func uuidFromSeed(seed int64, index int) string {
	sum := sha256.Sum256([]byte("SYNTH CLIENTFIXTURES " + strconv.FormatInt(seed, 10) +
		" " + strconv.Itoa(index)))
	b := sum[:16]
	b[6] = b[6]&0x0F | 0x40 // version 4
	b[8] = b[8]&0x3F | 0x80 // variant 1 (RFC 9562)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// WriteJSON writes HeaderLine as the first line, then the records as one
// JSON array.
func WriteJSON(w io.Writer, recs []Record) error {
	if _, err := io.WriteString(w, HeaderLine+"\n"); err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(recs)
}
