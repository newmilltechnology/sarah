package clientpg

import (
	"newmill-platform/internal/modules/clientrecord/clientsvc"
)

var _ clientsvc.Store = (*Store)(nil)
var _ clientsvc.ListStore = (*Store)(nil)
var _ clientsvc.WriteStore = (*Store)(nil)
