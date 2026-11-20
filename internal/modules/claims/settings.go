package claims

import "newmill-platform/internal/settings"

// The per-clinic settings of the Claims module. The core's internal/settings
// keeps the values, the ship-time locks and the Settings page; this module
// only declares them and reads them.
const (
	// SettingEnabled turns the Claims module on or off for a clinic. It is
	// off by default: deny by default.
	SettingEnabled = "claims.enabled"
	// SettingClearinghouse is the clearinghouse the clinic's claims go to.
	// Only "fake", the local in-memory fake, exists: choosing a real
	// clearinghouse is the operator's decision and is not built.
	SettingClearinghouse = "claims.clearinghouse"
)

// ClearinghouseFake is the one clearinghouse choice: the local fake.
const ClearinghouseFake = "fake"

// Settings returns the Claims module's settings declarations, for
// serverwire.ModuleSettings. The caller gets fresh values.
func Settings() []settings.Def {
	return []settings.Def{
		{
			Key:     SettingEnabled,
			Label:   "Insurance claims",
			Help:    "Turns on insurance claims for this clinic: claims, coverage, payers and remittances.",
			Kind:    settings.Bool,
			Default: "false",
		},
		{
			Key:     SettingClearinghouse,
			Label:   "Clearinghouse",
			Help:    "Where claims are sent. Only the built-in test clearinghouse is available; it sends nothing outside this computer.",
			Kind:    settings.Choice,
			Default: ClearinghouseFake,
			Choices: []string{ClearinghouseFake},
		},
	}
}
