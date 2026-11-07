package clientsvc

import (
	"newmill-platform/internal/modules/clientrecord/clientapi"
)

var _ clientapi.Lister = (*Service)(nil)
