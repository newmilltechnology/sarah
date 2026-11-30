// Package proplayer is what the property layer adds to the neutral
// customers base (plan v2, property step 6): its words for a customer. A
// resident is a customer record; the office's roles (admin and front
// desk) read and write it under the customers base's own grants, and the
// property module keeps only its own index of residents. Erasing stays
// allowed: the property module erases a former resident's record once
// their leases have ended. It holds no database.
package proplayer

import (
	"errors"

	"newmill-platform/internal/modules/customers/custapi"
)

// Words are a property company's words for a customer.
var Words = custapi.Words{One: "resident", Many: "residents", Former: "Former resident", InactiveLabel: "Moved out"}

// Registry is the part of the customers registry the layer uses.
type Registry interface {
	SetWords(custapi.Words) error
}

// Register gives the customers registry the property layer's words.
func Register(reg Registry) error {
	if reg == nil {
		return errors.New("proplayer: registry is required")
	}
	return reg.SetWords(Words)
}
