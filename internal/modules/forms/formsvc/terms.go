package formsvc

import (
	"context"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/forms"
)

// SignTerms is what a staff signing page shows before anyone signs: the
// business's consent wording, recorded with each signature, and the kinds
// of mark it allows. Neither is customer content.
type SignTerms struct {
	ConsentText  string
	Typed, Drawn bool
}

// SignTerms returns the signing terms as Sign would apply them now. Any
// staff member may read them; reading them is not audited, since they are
// the business's own wording.
func (s *Service) SignTerms(ctx context.Context, a authz.Actor) (SignTerms, error) {
	if !staff(a) {
		return SignTerms{}, s.refuse(ctx, a, ObjectResponse, "", forms.ErrForbidden)
	}
	kinds, err := s.c.Settings.Get(ctx, a.TenantID, forms.SettingSignatureKinds)
	if err != nil {
		return SignTerms{}, forms.ErrInternal
	}
	consent, err := s.c.Settings.Get(ctx, a.TenantID, forms.SettingConsentText)
	if err != nil {
		return SignTerms{}, forms.ErrInternal
	}
	if consent = strings.TrimSpace(consent); consent == "" {
		consent = forms.DefaultConsentText
	}
	return SignTerms{ConsentText: consent, Typed: forms.KindAllowed(kinds, forms.MarkTyped),
		Drawn: forms.KindAllowed(kinds, forms.MarkDrawn)}, nil
}
