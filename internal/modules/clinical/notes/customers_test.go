package notes

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
)

// knownCustomers says every customer id is known, for the tests whose
// subject is not the customer check.
type knownCustomers struct{}

func (knownCustomers) Exists(context.Context, string, authz.Actor, string) error { return nil }

type noCustomers struct{}

func (noCustomers) Exists(context.Context, string, authz.Actor, string) error {
	return errors.New("SYNTH not found")
}

// A note for a customer the customers module does not confirm is refused,
// and so is every note when no customer check is set (fail closed).
func TestWriteChecksTheCustomer(t *testing.T) {
	for name, c := range map[string]Customers{"unknown": noCustomers{}, "unset": nil} {
		svc, err := NewService(NewMemoryStore(), policies{}, audit.NewWriter(audit.NewMemoryStore()), func() time.Time { return synthDay })
		if err != nil {
			t.Fatal(err)
		}
		if c != nil {
			svc.WithCustomers(c)
		}
		if _, err := svc.Write(context.Background(), actor(synthClinician, authz.RoleClinician), synthClient, KindSession, "", synthDay, "SYNTH note"); !errors.Is(err, ErrBadNote) {
			t.Errorf("%s: Write = %v, want ErrBadNote", name, err)
		}
	}
}
