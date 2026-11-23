package reporting

import (
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/settings"
)

// The module's settings. Neither turns the module on or off.
const (
	SettingMaxRows     = "reporting.max_rows"
	SettingExportRoles = "reporting.export_roles"
)

// DefaultMaxRows is the row cap when no setting is read.
const DefaultMaxRows = 5000

// The choices of SettingExportRoles: which roles may export a report that
// carries a P1 or P2 column. A P0-only report exports for every role that
// may run it.
var exportChoices = []string{"admin", "admin,front_desk", "admin,front_desk,clinician"}

// Settings are the module's setting definitions.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: SettingMaxRows, Label: "Report row limit", Help: "The most rows one report run or export returns.",
			Kind: settings.Int, Default: strconv.Itoa(DefaultMaxRows), Min: 1, Max: 50000},
		{Key: SettingExportRoles, Label: "Who may export personal data", Help: "Roles that may export a report holding personal data as CSV.",
			Kind: settings.Choice, Default: exportChoices[0], Choices: append([]string(nil), exportChoices...)},
	}
}

// parseRoles reads a SettingExportRoles value; anything unexpected is
// admin alone.
func parseRoles(v string) map[authz.Role]bool {
	for _, c := range exportChoices {
		if c == v {
			out := map[authz.Role]bool{}
			for _, r := range strings.Split(v, ",") {
				out[authz.Role(r)] = true
			}
			return out
		}
	}
	return map[authz.Role]bool{authz.RoleAdmin: true}
}
