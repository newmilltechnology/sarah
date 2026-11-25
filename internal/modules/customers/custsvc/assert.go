package custsvc

import (
	"newmill-platform/internal/modules/customers/custapi"
)

var _ custapi.Lister = (*Service)(nil)
