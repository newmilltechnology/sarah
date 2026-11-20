package notify

import (
	"regexp"
	"strings"
	"unicode"
)

// syntheticSMS is the North American fictional range: any area code, then
// 555-0100 to 555-0199.
var syntheticSMS = regexp.MustCompile(`^\+1[2-9][0-9]{2}55501[0-9]{2}$`)

// syntheticDomains are the email domains reserved for examples (RFC 2606).
var syntheticDomains = map[string]bool{
	"example.com": true,
	"example.org": true,
	"example.net": true,
}

// IsSyntheticAddress reports whether to is an address in a range reserved
// for tests, so that no message can reach a real person while the platform
// runs on synthetic data only.
//
// Email: exactly one "@", no whitespace or control characters, at most 254
// bytes, a non-empty local part, and a domain (compared lower-case) that is
// example.com, example.org or example.net, or ends in ".invalid" or ".test".
// SMS: +1, an area code, then 555-0100 to 555-0199, digits only.
func IsSyntheticAddress(c Channel, to string) bool {
	switch c {
	case ChannelEmail:
		return syntheticEmail(to)
	case ChannelSMS:
		return syntheticSMS.MatchString(to)
	default:
		return false
	}
}

func syntheticEmail(to string) bool {
	if to == "" || len(to) > 254 || strings.Count(to, "@") != 1 {
		return false
	}
	for _, r := range to {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	at := strings.IndexByte(to, '@')
	local, domain := to[:at], strings.ToLower(to[at+1:])
	if local == "" || domain == "" {
		return false
	}
	if syntheticDomains[domain] {
		return true
	}
	for _, suffix := range []string{".invalid", ".test"} {
		if strings.HasSuffix(domain, suffix) && len(domain) > len(suffix) {
			return true
		}
	}
	return false
}
