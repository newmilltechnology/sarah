package messaging

import (
	"context"
	"strconv"
	"strings"

	"newmill-platform/internal/settings"
	"newmill-platform/internal/uploads"
)

// Setting keys. The core stores, locks and audits them; this module only
// declares and reads them. There is no on/off setting: a build includes the
// module or leaves it out.
const (
	SettingMaxBodyChars      = "messaging.max_body_chars"
	SettingCustomerMayStart  = "messaging.customer_may_start"
	SettingAlertQuietMinutes = "messaging.alert_quiet_minutes"
	SettingAlertChannel      = "messaging.alert_channel"
	SettingSenderName        = "messaging.sender_name"
	SettingAttachMaxMB       = "messaging.attachment_max_mb"
	SettingAttachTypes       = "messaging.attachment_types"
)

// Defaults and bounds.
const (
	DefaultMaxBodyChars = 4000
	MaxBodyChars        = 10000
	DefaultAttachMaxMB  = 25
	maxSenderChars      = 64
)

// Attachment type choices: what the choice setting allows.
var attachChoices = map[string][]string{
	"documents_images": {"application/pdf", "image/jpeg", "image/png"},
	"documents":        {"application/pdf"},
	"images":           {"image/jpeg", "image/png"},
}

// AllTypes is every type any choice allows: the core upload kind declares
// these, and the setting narrows them per business.
var AllTypes = []string{"application/pdf", "image/jpeg", "image/png"}

// MaxAttachBytes is the upload kind's ceiling; the setting narrows it.
const MaxAttachBytes = 100 << 20

// Settings declares the module's settings for the core's Settings page.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: SettingMaxBodyChars, Kind: settings.Int, Default: strconv.Itoa(DefaultMaxBodyChars), Min: 200, Max: MaxBodyChars,
			Label: "Longest message", Help: "The most characters one secure message may hold."},
		{Key: SettingCustomerMayStart, Kind: settings.Bool, Default: "true",
			Label: "Customers may start a conversation", Help: "When off, customers can only reply to conversations staff start."},
		{Key: SettingAlertQuietMinutes, Kind: settings.Int, Default: "10", Min: 0, Max: 60,
			Label: "Wait before alerting a customer (minutes)",
			Help:  "After a staff message, wait this long so several replies send one alert. The alert never says what the message says."},
		{Key: SettingAlertChannel, Kind: settings.Choice, Default: "email", Choices: []string{"email", "sms"},
			Label: "Alert customers by", Help: "How a customer hears there is a new secure message."},
		{Key: SettingSenderName, Kind: settings.Text, Default: "Your provider",
			Label: "Name on alerts", Help: "The business name a new-message alert is signed with. Nothing else about the message is sent."},
		{Key: SettingAttachMaxMB, Kind: settings.Int, Default: strconv.Itoa(DefaultAttachMaxMB), Min: 1, Max: MaxAttachBytes >> 20,
			Label: "Largest attachment (MB)", Help: "The largest file staff may attach to a message."},
		{Key: SettingAttachTypes, Kind: settings.Choice, Default: "documents_images", Choices: []string{"documents_images", "documents", "images"},
			Label: "Attachment types", Help: "PDF documents, JPEG and PNG images, or only one of the two."},
	}
}

// config is the settings one call reads.
type config struct {
	maxBody        int
	customerStart  bool
	quietMinutes   int
	channel        string
	senderName     string
	attachMaxBytes int64
	attachTypes    []string
}

// loadConfig reads the settings; a value it cannot read falls back to the
// default, and the stricter of the two where it matters.
func loadConfig(ctx context.Context, s *settings.Settings, tenantID string) config {
	c := config{maxBody: DefaultMaxBodyChars, customerStart: true, quietMinutes: 10, channel: "email",
		senderName: "Your provider", attachMaxBytes: DefaultAttachMaxMB << 20, attachTypes: attachChoices["documents_images"]}
	if s == nil {
		return c
	}
	if v, err := s.Get(ctx, tenantID, SettingMaxBodyChars); err == nil {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= MaxBodyChars {
			c.maxBody = n
		}
	}
	if v, err := s.Bool(ctx, tenantID, SettingCustomerMayStart); err == nil {
		c.customerStart = v
	}
	if v, err := s.Get(ctx, tenantID, SettingAlertQuietMinutes); err == nil {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 60 {
			c.quietMinutes = n
		}
	}
	if v, err := s.Get(ctx, tenantID, SettingAlertChannel); err == nil && (v == "email" || v == "sms") {
		c.channel = v
	}
	if v, err := s.Get(ctx, tenantID, SettingSenderName); err == nil {
		v = strings.TrimSpace(v)
		if v != "" && len([]rune(v)) <= maxSenderChars && !strings.Contains(v, "{{") && !strings.Contains(v, "}}") {
			c.senderName = v
		}
	}
	if v, err := s.Get(ctx, tenantID, SettingAttachMaxMB); err == nil {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && int64(n)<<20 <= MaxAttachBytes {
			c.attachMaxBytes = int64(n) << 20
		}
	}
	if v, err := s.Get(ctx, tenantID, SettingAttachTypes); err == nil {
		if t, ok := attachChoices[v]; ok {
			c.attachTypes = t
		}
	}
	return c
}

// UploadKindDef is the core upload kind for attachments, with the checks
// the Service makes. MaxBytes and Types are the ceilings; the settings
// narrow them when an attachment is declared.
func (s *Service) UploadKindDef() uploads.Kind {
	return uploads.Kind{Module: Name, Name: UploadKind, MaxBytes: MaxAttachBytes, Types: AllTypes,
		MayUpload: s.mayUpload, MayRead: s.mayRead, Attached: s.attached}
}
