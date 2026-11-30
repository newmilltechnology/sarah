package clinicallayer

import (
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/phiguard"
)

// Intake moved out of the portal into the clinical layer (plan v2): the
// clinic's intake form is a template of the neutral forms module, which a
// clinic sends as a forms.sign link and whose answers are a forms
// response on the client's record. The layer gives the clinic its sample
// intake template; the clinic changes or replaces it in Forms.

// IntakeTemplateName is the sample intake template's name.
const IntakeTemplateName = "SYNTH Sample intake"

// IntakeDefinition is the sample intake template's fields: the questions
// the portal's intake form asked, unchanged, signed by the client.
func IntakeDefinition() forms.Definition {
	return forms.Definition{
		Signature: forms.SignatureOneSigner,
		Statement: "SYNTH I confirm these answers are mine.",
		Fields: []forms.Field{
			{Key: "preferred_name", Label: "SYNTH What should we call you?", Kind: forms.KindText, Class: phiguard.P1},
			{Key: "reason_for_visit", Label: "SYNTH What brings you in?", Kind: forms.KindLongText, Required: true},
			{Key: "prior_therapy", Label: "SYNTH Have you seen a therapist before?", Kind: forms.KindYesNo, Required: true},
			{Key: "last_seen", Label: "SYNTH When did you last see one?", Kind: forms.KindDate},
			{Key: "contact_time", Label: "SYNTH Best time to reach you", Kind: forms.KindChoice,
				Options: []string{"SYNTH Morning", "SYNTH Afternoon", "SYNTH Evening"}, Class: phiguard.P1},
		},
	}
}
