package reminders

import (
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// TemplateID is the appointment reminder this module registers with the
// notifications module. It moves to the scheduling module with the reminder
// job (plan v2, step 5).
const TemplateID notify.TemplateID = "reminders.appointment"

// The reminder's placeholders.
const (
	// VarSenderName is the name the business signs reminders with (P0).
	VarSenderName = "sender_name"
	// VarDate is the appointment day, as the run formats it (P1).
	VarDate = "date"
	// VarTime is the appointment time, as the run formats it (P1).
	VarTime = "time"
	// VarStaffName is the staff member's name, carried only by the Lower
	// texts (P1).
	VarStaffName = "staff_name"
)

// Templates is the reminder's wording. The Full texts follow the
// minimum-content rule: who is reminding, the day and the time, and nothing
// about the staff member, the kind of appointment or its reason. The Lower
// texts may add the staff member's name, for a business that is not
// HIPAA-covered and has lowered the notification_content switch.
func Templates() []notify.Template {
	return []notify.Template{{
		ID: TemplateID,
		Vars: []notify.Var{
			{Name: VarSenderName, Class: phiguard.P0},
			{Name: VarDate, Class: phiguard.P1},
			{Name: VarTime, Class: phiguard.P1},
			{Name: VarStaffName, Class: phiguard.P1, LowerOnly: true},
		},
		Texts: []notify.Text{
			{Channel: notify.ChannelEmail, Level: switches.Full, Subject: "Appointment reminder",
				Body: "Hello,\n\nThis is a reminder from {{sender_name}} of your appointment on {{date}} at {{time}}.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
			{Channel: notify.ChannelEmail, Level: switches.Lower, Subject: "Appointment reminder",
				Body: "Hello,\n\nThis is a reminder from {{sender_name}} of your appointment with {{staff_name}} on {{date}} at {{time}}.\n\nReply C to confirm. To cancel or change it, please contact the office.\n"},
			{Channel: notify.ChannelSMS, Level: switches.Full,
				Body: "{{sender_name}}: reminder of your appointment {{date}} at {{time}}. Reply C to confirm."},
			{Channel: notify.ChannelSMS, Level: switches.Lower,
				Body: "{{sender_name}}: reminder of your appointment with {{staff_name}} {{date}} at {{time}}. Reply C to confirm."},
		},
	}}
}
