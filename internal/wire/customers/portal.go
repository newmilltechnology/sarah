package customers

import (
	"errors"
	"path/filepath"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/customerweb"
	"newmill-platform/internal/customerweb/customerpg"
	"newmill-platform/internal/module"
)

// Portal builds the customers' sign-in and the pages registered behind
// it, for the portal listener of the server's clinic (c.Server.ClinicID).
// The directory is the service this module publishes as
// "customers.directory"; no directory (no customers module in the build,
// or one that publishes none) means no customer portal: nil, nil. Codes go
// to the local dev outbox under the server's data folder until a sending
// vendor is chosen. Only a build that carries the customers module links
// the customer portal.
func Portal(c *module.Context) (*customerweb.Portal, error) {
	if c == nil {
		return nil, nil
	}
	dir, ok := module.Get[customerweb.Directory](c, ServiceCustomerDirectory)
	if !ok || dir == nil {
		return nil, nil
	}
	if c.Server.DataDir == "" {
		return nil, errors.New("customer portal needs a data folder")
	}
	sender, err := customerweb.NewDevSender(filepath.Join(c.Server.DataDir, "dev-outbox"), time.Now)
	if err != nil {
		return nil, errors.New("customer portal")
	}
	p, err := customerweb.New(customerweb.Deps{Store: customerpg.New(c.Pool), Directory: dir, Sender: sender,
		Audit: audit.NewWriter(pgstore.New(c.Pool)), FieldKey: c.FieldKey, ClinicID: c.Server.ClinicID, Clock: time.Now})
	if err != nil {
		return nil, errors.New("customer portal")
	}
	return p, nil
}
