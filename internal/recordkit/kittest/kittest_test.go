package kittest

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

func TestKit(t *testing.T) {
	r := recordkit.Roles(authz.RoleAdmin)
	k := New(t, recordkit.Spec{Module: "synthkit", Label: "SYNTH", Read: r, Write: r, Kinds: []recordkit.Kind{{Name: "thing", Label: "Thing",
		Plural: "Things", Statuses: []string{"open", "shut"}, Moves: map[string][]string{"open": {"shut"}},
		Fields: []recordkit.Field{{Key: "who", Label: "Who", Type: recordkit.Ref, RefType: "customer"}}}},
		Views: []recordkit.View{{Key: "n", Label: "N", Build: func(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
			return recordkit.Table{}, nil
		}}}})
	if k.As(authz.RoleAdmin) != k.As(authz.RoleAdmin) {
		t.Fatal("actors differ")
	}
	c := k.Ref("customer")
	rec := k.Create(authz.RoleAdmin, "thing", "", map[string]string{"who": c})
	if err := k.Try(authz.RoleAdmin, "thing", "", map[string]string{"who": k.ID()}); !Is(err, recordkit.ErrInvalid) {
		t.Fatalf("unknown ref %v", err)
	}
	if k.Move(authz.RoleAdmin, rec, "shut").Status != "shut" {
		t.Fatal("move")
	}
	if tab := k.Report(authz.RoleAdmin, "n"); tab.Rows == nil {
		t.Fatal("report rows nil")
	}
}
