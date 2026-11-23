package clientsvc

import (
	"newmill-platform/internal/modules/customers/clientapi"
)

var _ clientapi.Lister = (*Service)(nil)
