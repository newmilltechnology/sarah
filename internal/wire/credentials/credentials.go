// Package credentials wires the credentials record module into a build: its table, its
// service and its staff routes under /v1/credentials (internal/recordkit/kitwire).
package credentials

import (
	"newmill-platform/internal/module"
	credentialsm "newmill-platform/internal/modules/credentials"
	credentialsmigrations "newmill-platform/internal/modules/credentials/migrations"
	"newmill-platform/internal/recordkit/kitwire"
)

// Module is the credentials module. It requires documents, whose owner registry
// checks its references and keeps files on its records.
func Module() module.Module {
	return kitwire.Module(credentialsm.Spec(), credentialsmigrations.FS, "documents")
}
