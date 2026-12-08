//go:build !assembly || a_clinic || a_allied || a_medspa || a_homecare || a_vet || a_accounting || a_law || a_trades || a_petcare || a_fitness || a_autorepair || a_nonprofit

package seeddemo

import (
	"strings"

	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custfixtures"
)

// synthClient turns a fixture record into a client record marked SYNTH.
func synthClient(r custfixtures.Record) customers.Customer {
	name := r.LegalName
	if !strings.HasPrefix(name, "SYNTH") {
		name = "SYNTH " + name
	}
	return customers.Customer{
		LegalName: name, PreferredName: r.PreferredName, DateOfBirth: r.DateOfBirth,
		Phone: r.Phone, Email: r.Email, AddressLine1: r.AddressLine1, City: r.City, Region: r.Region,
		ContactPrefs: customers.ContactPrefs{Channels: []custapi.Channel{custapi.ChannelEmail}},
		Synthetic:    true,
	}
}
