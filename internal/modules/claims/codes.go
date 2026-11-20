package claims

import "regexp"

// Format checks for the code sets a claim carries. They check shape only:
// whether a code is in the current code set, or billable for a payer, is the
// payer's and the clearinghouse's to answer.

var (
	// ICD-10-CM: a letter, two characters (digit then digit or letter), then
	// optionally a decimal point and one to four letters or digits. The point
	// may be present or absent; NormalizeICD10 drops it.
	icd10Pattern = regexp.MustCompile(`^[A-Z][0-9][0-9A-Z](\.?[0-9A-Z]{1,4})?$`)
	// CPT: five digits, or four digits and F (Category II) or T (Category
	// III); HCPCS Level II: a letter A-V and four digits.
	procedurePattern = regexp.MustCompile(`^([0-9]{4}[0-9FT]|[A-V][0-9]{4})$`)
	// A procedure modifier is two letters or digits.
	modifierPattern = regexp.MustCompile(`^[0-9A-Z]{2}$`)
	// A place of service code is two digits.
	posPattern = regexp.MustCompile(`^[0-9]{2}$`)
	// A provider taxonomy code is ten characters ending in X.
	taxonomyPattern = regexp.MustCompile(`^[0-9]{3}[0-9A-Z]{6}X$`)
	// Payer ids, member ids and payer claim control numbers: letters, digits
	// and hyphens only, so no X12 separator can ride inside one.
	idPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]*$`)
	// A CARC is one to three digits, or a letter and one or two digits.
	carcPattern = regexp.MustCompile(`^([0-9]{1,3}|[A-Z][0-9]{1,2})$`)
)

// ValidICD10 reports whether code has the shape of an ICD-10-CM code.
func ValidICD10(code string) bool { return icd10Pattern.MatchString(code) }

// NormalizeICD10 returns code without its decimal point, the form X12 sends.
func NormalizeICD10(code string) string {
	out := make([]byte, 0, len(code))
	for i := 0; i < len(code); i++ {
		if code[i] != '.' {
			out = append(out, code[i])
		}
	}
	return string(out)
}

// ValidProcedure reports whether code has the shape of a CPT or HCPCS Level II
// code.
func ValidProcedure(code string) bool { return procedurePattern.MatchString(code) }

// ValidModifier reports whether m has the shape of a procedure modifier.
func ValidModifier(m string) bool { return modifierPattern.MatchString(m) }

// ValidPlaceOfService reports whether pos has the shape of a place of service
// code.
func ValidPlaceOfService(pos string) bool { return posPattern.MatchString(pos) }

// ValidTaxonomy reports whether t has the shape of a provider taxonomy code.
func ValidTaxonomy(t string) bool { return taxonomyPattern.MatchString(t) }

// ValidCARC reports whether r has the shape of a Claim Adjustment Reason Code.
func ValidCARC(r string) bool { return carcPattern.MatchString(r) }

// validID reports whether s is a safe identifier of at most max characters.
func validID(s string, max int) bool {
	return len(s) <= max && idPattern.MatchString(s)
}

// ValidNPI reports whether npi is ten digits whose last digit is the Luhn
// check digit computed over the prefix 80840 and the first nine digits, as
// the NPI standard defines it.
func ValidNPI(npi string) bool {
	if len(npi) != 10 {
		return false
	}
	for i := 0; i < 10; i++ {
		if npi[i] < '0' || npi[i] > '9' {
			return false
		}
	}
	d, ok := NPICheckDigit(npi[:9])
	return ok && d == npi[9]
}

// NPICheckDigit returns the check digit for the first nine digits of an NPI,
// as an ASCII digit. ok is false when first9 is not nine digits.
func NPICheckDigit(first9 string) (digit byte, ok bool) {
	if len(first9) != 9 {
		return 0, false
	}
	full := "80840" + first9
	sum := 0
	// Walk right to left; the rightmost digit of the number without its check
	// digit is doubled, and so is every second digit from there.
	for i := len(full) - 1; i >= 0; i-- {
		c := full[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		v := int(c - '0')
		if (len(full)-1-i)%2 == 0 {
			v *= 2
			if v > 9 {
				v -= 9
			}
		}
		sum += v
	}
	return byte('0' + (10-sum%10)%10), true
}
