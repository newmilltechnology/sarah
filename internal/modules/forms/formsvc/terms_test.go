package formsvc_test

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/phiguard"
)

func TestSignTerms(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	got, err := e.svc.SignTerms(ctx, e.front)
	if err != nil || got.ConsentText != forms.DefaultConsentText || !got.Typed || !got.Drawn {
		t.Fatalf("default terms = %+v, %v", got, err)
	}
	if err := e.set.Set(ctx, e.tenant, forms.SettingSignatureKinds, forms.KindsTyped, e.admin.UserID, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.set.Set(ctx, e.tenant, forms.SettingConsentText, " SYNTH custom consent wording. ", e.admin.UserID, e.now); err != nil {
		t.Fatal(err)
	}
	got, err = e.svc.SignTerms(ctx, e.clin)
	if err != nil || got.ConsentText != "SYNTH custom consent wording." || !got.Typed || got.Drawn {
		t.Fatalf("set terms = %+v, %v", got, err)
	}
	for _, a := range []authz.Actor{e.tech, {}} {
		if _, err := e.svc.SignTerms(ctx, a); code(err) != phiguard.ErrForbidden {
			t.Errorf("role %q read the terms: %v", a.Role, err)
		}
	}
}
