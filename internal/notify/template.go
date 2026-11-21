package notify

import (
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// TemplateID names a message template. The texts are fixed in code; callers
// supply only variables.
type TemplateID string

// TemplateAppointmentReminder is the appointment reminder.
const TemplateAppointmentReminder TemplateID = "appointment.reminder"

// Property management's tenant notices: rent due, and rent not received.
// They use only sender_name and date, at every level.
const (
	TemplatePropertyRentDue  TemplateID = "property.rent_due"
	TemplatePropertyRentLate TemplateID = "property.rent_late"
	// TemplatePropertyEntryNotice tells a resident someone will enter their
	// home: no address, no name, no reason.
	TemplatePropertyEntryNotice TemplateID = "property.entry_notice"
	// TemplatePropertyEmergencyAlert tells staff an emergency request came
	// in: no address, no name, no reason.
	TemplatePropertyEmergencyAlert TemplateID = "property.emergency_alert"
)

// Placeholders a template may use, with their class. Nothing above P1 is a
// placeholder at any level, and there is no way to add one at run time.
const (
	// VarSenderName is the name the clinic chooses to sign reminders with.
	VarSenderName = "sender_name"
	// VarDate is the appointment day as the caller formats it.
	VarDate = "date"
	// VarTime is the appointment time as the caller formats it.
	VarTime = "time"
	// VarClinicianName is the clinician's name, used only at the Lower level.
	VarClinicianName = "clinician_name"
)

// placeholderClass is the class of every placeholder any template uses.
var placeholderClass = map[string]phiguard.Class{
	VarSenderName:    phiguard.P0,
	VarDate:          phiguard.P1,
	VarTime:          phiguard.P1,
	VarClinicianName: phiguard.P1,
}

// maxValue is the longest value, in runes, a placeholder may take.
const maxValue = 64

// maxSMS is the longest SMS body, in runes.
const maxSMS = 320

// text is one channel's wording of a template at one level.
type text struct {
	subject string // email only
	body    string
}

type textKey struct {
	id      TemplateID
	channel Channel
	level   switches.Level
}

// texts holds every template. The Full level is the minimum-content rule: no
// clinician, no appointment type, no reason, no clinical word. Lower is only
// for a clinic that is not HIPAA-covered and has lowered the
// notification_content switch.
var texts = map[textKey]text{
	{TemplateAppointmentReminder, ChannelEmail, switches.Full}: {
		subject: "Appointment reminder",
		body:    "Hello,\n\nThis is a reminder from {{sender_name}} of your appointment on {{date}} at {{time}}.\n\nReply C to confirm. To cancel or change it, please contact the office.\n",
	},
	{TemplateAppointmentReminder, ChannelEmail, switches.Lower}: {
		subject: "Appointment reminder",
		body:    "Hello,\n\nThis is a reminder from {{sender_name}} of your appointment with {{clinician_name}} on {{date}} at {{time}}.\n\nReply C to confirm. To cancel or change it, please contact the office.\n",
	},
	{TemplateAppointmentReminder, ChannelSMS, switches.Full}: {
		body: "{{sender_name}}: reminder of your appointment {{date}} at {{time}}. Reply C to confirm.",
	},
	{TemplateAppointmentReminder, ChannelSMS, switches.Lower}: {
		body: "{{sender_name}}: reminder of your appointment with {{clinician_name}} {{date}} at {{time}}. Reply C to confirm.",
	},
	{TemplatePropertyRentDue, ChannelEmail, switches.Full}:         rentDueEmail,
	{TemplatePropertyRentDue, ChannelEmail, switches.Lower}:        rentDueEmail,
	{TemplatePropertyRentDue, ChannelSMS, switches.Full}:           rentDueSMS,
	{TemplatePropertyRentDue, ChannelSMS, switches.Lower}:          rentDueSMS,
	{TemplatePropertyRentLate, ChannelEmail, switches.Full}:        rentLateEmail,
	{TemplatePropertyRentLate, ChannelEmail, switches.Lower}:       rentLateEmail,
	{TemplatePropertyRentLate, ChannelSMS, switches.Full}:          rentLateSMS,
	{TemplatePropertyRentLate, ChannelSMS, switches.Lower}:         rentLateSMS,
	{TemplatePropertyEntryNotice, ChannelEmail, switches.Full}:     entryEmail,
	{TemplatePropertyEntryNotice, ChannelEmail, switches.Lower}:    entryEmail,
	{TemplatePropertyEntryNotice, ChannelSMS, switches.Full}:       entrySMS,
	{TemplatePropertyEntryNotice, ChannelSMS, switches.Lower}:      entrySMS,
	{TemplatePropertyEmergencyAlert, ChannelEmail, switches.Full}:  alertEmail,
	{TemplatePropertyEmergencyAlert, ChannelEmail, switches.Lower}: alertEmail,
	{TemplatePropertyEmergencyAlert, ChannelSMS, switches.Full}:    alertSMS,
	{TemplatePropertyEmergencyAlert, ChannelSMS, switches.Lower}:   alertSMS,
}

// The entry notice and the emergency alert read the same at both levels.
var (
	entryEmail = text{
		subject: "Notice of entry",
		body:    "Hello,\n\nThis is a notice from {{sender_name}} that someone will need to enter your home on {{date}} at {{time}}.\n\nTo ask about it, please contact the office.\n",
	}
	entrySMS   = text{body: "{{sender_name}}: notice that someone will need to enter your home {{date}} at {{time}}. To ask about it, please contact the office."}
	alertEmail = text{
		subject: "Emergency maintenance request",
		body:    "{{sender_name}}: an emergency maintenance request came in on {{date}} at {{time}}.\n\nOpen Bedstone to see it.\n",
	}
	alertSMS = text{body: "{{sender_name}}: an emergency maintenance request came in {{date}} at {{time}}. Open Bedstone to see it."}
)

// The rent notices read the same at both levels: they carry nothing beyond
// the sender and the date.
var (
	rentDueEmail = text{
		subject: "Rent reminder",
		body:    "Hello,\n\nThis is a reminder from {{sender_name}} that rent is due on {{date}}.\n\nTo pay or ask about it, please contact the office.\n",
	}
	rentDueSMS    = text{body: "{{sender_name}}: reminder that rent is due {{date}}. To pay or ask about it, please contact the office."}
	rentLateEmail = text{
		subject: "Rent not received",
		body:    "Hello,\n\nThis is a reminder from {{sender_name}} that rent due on {{date}} has not been received.\n\nTo pay or ask about it, please contact the office.\n",
	}
	rentLateSMS = text{body: "{{sender_name}}: rent due {{date}} has not been received. To pay or ask about it, please contact the office."}
)

// Errors returned by Fill. Each is a *phiguard.ClientError with the invalid
// code; its text is the code only and never names a placeholder or a value.
var (
	// ErrUnknownTemplate means an unknown template, channel or level.
	ErrUnknownTemplate error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrMissingVar means a placeholder of the text has no value.
	ErrMissingVar error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrVarNotAllowed means a variable the text does not use was given.
	ErrVarNotAllowed error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrBadValue means a value is too long or holds a forbidden character.
	ErrBadValue error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrTooLong means an SMS body would pass 320 characters.
	ErrTooLong error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
)

// Rendered is a filled template. Subject and Body are P1 PHI.
type Rendered struct {
	TemplateID TemplateID
	Channel    Channel
	Subject    string
	Body       string
}

// String shows the template id and channel only.
func (r Rendered) String() string {
	return "notify.Rendered{template_id=" + string(r.TemplateID) + " channel=" + string(r.Channel) + "}"
}

// GoString is String, so %#v shows no PHI either.
func (r Rendered) GoString() string { return r.String() }

// LogValue logs the template id and channel only.
func (r Rendered) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("template_id", string(r.TemplateID)),
		slog.String("channel", string(r.Channel)),
	)
}

// Fill renders template id for channel c at level, from vars.
//
// Every placeholder of the chosen text needs a non-empty value; a key in vars
// that the text does not use is refused, never dropped, so a caller that
// passes clinician_name at Full finds out. A value is at most 64 characters
// and holds no control character, newline, "{{" or "}}". Substitution is one
// pass: a value is never scanned for placeholders. An SMS body is at most 320
// characters.
func Fill(id TemplateID, c Channel, level switches.Level, vars map[string]string) (Rendered, error) {
	t, ok := texts[textKey{id, c, level}]
	if !ok {
		return Rendered{}, ErrUnknownTemplate
	}
	used := placeholders(t.subject + t.body)
	for k := range vars {
		if !used[k] {
			return Rendered{}, ErrVarNotAllowed
		}
	}
	for k := range used {
		v, ok := vars[k]
		if !ok || v == "" {
			return Rendered{}, ErrMissingVar
		}
		if !goodValue(v) {
			return Rendered{}, ErrBadValue
		}
	}
	r := Rendered{TemplateID: id, Channel: c, Subject: substitute(t.subject, vars), Body: substitute(t.body, vars)}
	if c == ChannelSMS && utf8.RuneCountInString(r.Body) > maxSMS {
		return Rendered{}, ErrTooLong
	}
	return r, nil
}

// goodValue reports whether v may fill a placeholder.
func goodValue(v string) bool {
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > maxValue {
		return false
	}
	if strings.Contains(v, "{{") || strings.Contains(v, "}}") {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// placeholders returns the names of the {{name}} placeholders in s.
func placeholders(s string) map[string]bool {
	out := map[string]bool{}
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			return out
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			return out
		}
		out[s[i+2:i+2+j]] = true
		s = s[i+2+j+2:]
	}
}

// substitute replaces each {{name}} in s with vars[name], in one pass.
func substitute(s string, vars map[string]string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := strings.Index(s[i+2:], "}}")
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(vars[s[i+2:i+2+j]])
		s = s[i+2+j+2:]
	}
}
