// Package conforms holds the construction layer's sample form templates.
// They are templates of the neutral forms module: the office sends or fills
// them in Forms, and each response is filed on a job site or a safety check
// (the construction owners the module registers with documents). The layer
// gives a business these samples; it changes or replaces them in Forms.
//
// Like every sample, they are synthetic: names and labels carry SYNTH.
package conforms

import (
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/phiguard"
)

// Sample is one sample template: its name and its fields.
type Sample struct {
	Name       string
	Definition forms.Definition
}

func yes(key, label string) forms.Field {
	return forms.Field{Key: key, Label: "SYNTH " + label, Kind: forms.KindYesNo, Required: true}
}

func text(key, label string, required bool) forms.Field {
	return forms.Field{Key: key, Label: "SYNTH " + label, Kind: forms.KindText, Required: required}
}

func long(key, label string, required bool) forms.Field {
	return forms.Field{Key: key, Label: "SYNTH " + label, Kind: forms.KindLongText, Required: required}
}

func date(key, label string) forms.Field {
	return forms.Field{Key: key, Label: "SYNTH " + label, Kind: forms.KindDate, Required: true}
}

func info(key, label, body string) forms.Field {
	return forms.Field{Key: key, Label: "SYNTH " + label, Kind: forms.KindInfo, Text: "SYNTH " + body}
}

// Samples returns the construction sample templates, in a fixed order.
func Samples() []Sample {
	return []Sample{
		{Name: "SYNTH Sample incident report", Definition: forms.Definition{
			Signature: forms.SignatureOneSigner,
			Statement: "SYNTH This is a true account of what happened, as far as I know.",
			Fields: []forms.Field{
				info("about", "About this report", "Each person involved in an incident, close call or first aid case fills one in the same day. File it on the job site."),
				date("incident_date", "Day it happened"),
				text("incident_time", "About what time", true),
				{Key: "kind", Label: "SYNTH What kind of incident", Kind: forms.KindChoice, Required: true,
					Options: []string{"SYNTH Close call", "SYNTH First aid", "SYNTH Injury", "SYNTH Damage to property or equipment"}},
				long("what_happened", "What happened, step by step", true),
				// An injury is about the person filing: never below P2.
				{Key: "injury", Label: "SYNTH Any injury, and where on the body", Kind: forms.KindLongText, Class: phiguard.P2},
				yes("first_aid_given", "Was first aid given"),
				yes("medical_care", "Did anyone go to a clinic or hospital"),
				text("witnesses", "Who saw it", false),
				yes("supervisor_told", "Was the supervisor told"),
				long("prevent", "What would stop it happening again", false),
			}}},
		{Name: "SYNTH Sample site orientation sign-off", Definition: forms.Definition{
			Signature: forms.SignatureOneSigner,
			Statement: "SYNTH I was shown each of these on this site before starting work.",
			Fields: []forms.Field{
				info("about", "About this sign-off", "Everyone new to a site signs this on their first day there. File it on the job site."),
				date("orientation_date", "Day of the orientation"),
				text("given_by", "Who gave the orientation", true),
				yes("muster_point", "Exits and the meeting point in an emergency"),
				yes("first_aid_kit", "Where the first aid kit is"),
				yes("extinguisher", "Where the fire extinguishers are"),
				yes("hospital", "The nearest hospital and how to get there"),
				yes("site_hazards", "The hazards on this site"),
				yes("ppe", "The protective equipment this site needs"),
				yes("reporting", "How to report a hazard or an incident"),
			}}},
		{Name: "SYNTH Sample health and safety manual acknowledgment", Definition: forms.Definition{
			Signature: forms.SignatureOneSigner,
			Statement: "SYNTH I have read the company health and safety manual and will follow it.",
			Fields: []forms.Field{
				info("about", "About this acknowledgment", "Each person signs this when they start, and again when the manual changes."),
				date("read_date", "Day you read it"),
				text("manual_version", "Manual version or date", false),
				yes("questions_answered", "Were your questions answered"),
			}}},
		{Name: "SYNTH Sample monthly fire extinguisher check", Definition: forms.Definition{
			Signature: forms.SignatureOneSigner,
			Statement: "SYNTH I checked this extinguisher today.",
			Fields: []forms.Field{
				date("check_date", "Day of the check"),
				text("location", "Where the extinguisher is", true),
				yes("accessible", "Easy to reach and not blocked"),
				yes("pressure", "Gauge needle in the green"),
				yes("pin_seal", "Pin and seal in place"),
				yes("no_damage", "No dents, rust, leaks or a damaged hose"),
				yes("tag_current", "Inspection tag up to date"),
				long("action", "Anything that needs fixing or replacing", false),
			}}},
		{Name: "SYNTH Sample monthly first aid kit check", Definition: forms.Definition{
			Signature: forms.SignatureOneSigner,
			Statement: "SYNTH I checked this kit today.",
			Fields: []forms.Field{
				date("check_date", "Day of the check"),
				text("location", "Where the kit is", true),
				yes("complete", "Every item on the kit's list is there"),
				yes("in_date", "Nothing is past its expiry date"),
				yes("clean_dry", "The kit is clean and dry"),
				long("restocked", "What was used or restocked", false),
			}}},
	}
}
