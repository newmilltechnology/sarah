package forms

import "newmill-platform/internal/settings"

// Setting keys. The core stores, locks and audits them; this module only
// declares and reads them. There is no on/off setting: a build without the
// module has no forms.
const (
	SettingSignatureKinds = "forms.signature_kinds"
	SettingConsentText    = "forms.esign_consent_text"
)

// Values of forms.signature_kinds.
const (
	KindsTypedOrDrawn = "typed_or_drawn"
	KindsTyped        = "typed"
	KindsDrawn        = "drawn"
)

// DefaultConsentText is the neutral default consent wording. Whether it is
// enough for any law is not known; it makes no such claim.
const DefaultConsentText = "I agree to sign this form electronically, and that my electronic signature counts as my signature on it."

// Settings declares the module's settings for the core's Settings page.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: SettingSignatureKinds, Kind: settings.Choice, Default: KindsTypedOrDrawn,
			Choices: []string{KindsTypedOrDrawn, KindsTyped, KindsDrawn},
			Label:   "Signature kinds",
			Help:    "How a person may sign a form: a typed name, a drawn signature, or either."},
		{Key: SettingConsentText, Kind: settings.Text, Default: DefaultConsentText,
			Label: "Electronic signature consent wording",
			Help:  "Shown with a tick box before anyone signs. The signer's copy keeps the wording they agreed to."},
	}
}

// KindAllowed reports whether mark kind k is allowed by the setting value v.
// An unknown value allows nothing.
func KindAllowed(v, k string) bool {
	switch v {
	case KindsTypedOrDrawn:
		return k == MarkTyped || k == MarkDrawn
	case KindsTyped:
		return k == MarkTyped
	case KindsDrawn:
		return k == MarkDrawn
	}
	return false
}
