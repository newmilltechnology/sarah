package custpg

import (
	"newmill-platform/internal/modules/customers/custsvc"
)

var _ custsvc.Store = (*Store)(nil)
var _ custsvc.ListStore = (*Store)(nil)
var _ custsvc.WriteStore = (*Store)(nil)
