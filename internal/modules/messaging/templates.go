package messaging

import (
	"newmill-platform/internal/notify"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// TemplateID is the neutral new-message alert this module registers with
// the notifications module. A layer may register its own wording under its
// own id and hand that id to the alert job instead.
const TemplateID notify.TemplateID = "messaging.new_message"

// VarSenderName is the business name the alert is signed with (P0).
const VarSenderName = "sender_name"

// Templates is the alert's wording. Minimum content at every level: who the
// message is from, and that it is waiting in the portal. Never the subject,
// the body, a staff member's name or an attachment. There is no Lower text,
// so a lowered notification_content switch changes nothing here.
func Templates() []notify.Template {
	return []notify.Template{{
		ID:   TemplateID,
		Vars: []notify.Var{{Name: VarSenderName, Class: phiguard.P0}},
		Texts: []notify.Text{
			{Channel: notify.ChannelEmail, Level: switches.Full, Subject: "You have a new secure message",
				Body: "Hello,\n\n{{sender_name}} sent you a secure message. Please sign in to the portal to read it.\n"},
			{Channel: notify.ChannelSMS, Level: switches.Full,
				Body: "{{sender_name}}: you have a new secure message. Please sign in to the portal to read it."},
		},
	}}
}
