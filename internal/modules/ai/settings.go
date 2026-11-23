package ai

import (
	"context"
	"strconv"

	"newmill-platform/internal/settings"
)

// Setting keys. The core stores, locks and audits them; this module only
// declares and reads them. There is no on/off setting: a build includes
// the module or leaves it out, and with no endpoint configured it answers
// "unavailable".
const (
	SettingMaxPerUserPerHour   = "ai.max_per_user_per_hour"
	SettingMaxPerTenantPerHour = "ai.max_per_tenant_per_hour"
	SettingMaxConcurrent       = "ai.max_concurrent"
	SettingMaxQueued           = "ai.max_queued"
	SettingRequestTimeout      = "ai.request_timeout_seconds"
	SettingMaxInputChars       = "ai.max_input_chars"
	SettingMaxOutputTokens     = "ai.max_output_tokens"
	SettingSuggestionTTL       = "ai.suggestion_ttl_minutes"
)

// intSetting is one integer setting with its default and bounds.
type intSetting struct {
	key, label, help string
	def, min, max    int
}

var intSettings = []intSetting{
	{SettingMaxPerUserPerHour, "AI requests per person per hour", "The most suggestions one person may ask for in an hour.", 60, 1, 1000},
	{SettingMaxPerTenantPerHour, "AI requests per hour", "The most suggestions the whole business may ask for in an hour.", 600, 1, 10000},
	{SettingMaxConcurrent, "AI requests at once", "How many suggestions the local model works on at the same time.", 1, 1, MaxWorkers},
	{SettingMaxQueued, "AI requests waiting", "The most suggestions that may wait for the local model.", 20, 1, QueueCap},
	{SettingRequestTimeout, "AI time limit (seconds)", "A suggestion the local model has not finished in this time fails.", 180, 10, 900},
	{SettingMaxInputChars, "AI input limit (characters)", "The most characters of a record sent to the local model at once.", 24000, 1000, MaxInputCeiling},
	{SettingMaxOutputTokens, "AI output limit (tokens)", "The longest answer the local model may write.", 1024, 64, 8192},
	{SettingSuggestionTTL, "Keep AI suggestions (minutes)", "A suggestion not used or discarded in this time is deleted.", 60, 5, 1440},
}

// Settings declares the module's settings for the core's Settings page.
func Settings() []settings.Def {
	out := make([]settings.Def, 0, len(intSettings))
	for _, s := range intSettings {
		out = append(out, settings.Def{Key: s.key, Label: s.label, Help: s.help, Kind: settings.Int,
			Default: strconv.Itoa(s.def), Min: s.min, Max: s.max})
	}
	return out
}

// SettingsReader reads a clinic's setting (*settings.Settings).
type SettingsReader interface {
	Get(ctx context.Context, tenantID, key string) (string, error)
}

// intOf reads key; anything missing, unreadable or out of bounds is the
// default.
func intOf(ctx context.Context, s SettingsReader, tenantID, key string) int {
	for _, d := range intSettings {
		if d.key != key {
			continue
		}
		if s == nil {
			return d.def
		}
		v, err := s.Get(ctx, tenantID, key)
		if err != nil {
			return d.def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < d.min || n > d.max {
			return d.def
		}
		return n
	}
	return 0
}
