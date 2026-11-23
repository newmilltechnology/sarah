package videovisits

import "regexp"

// Words are what a guest's page calls the person they meet. This module is
// neutral and says "host"; an industry layer passes its own word, such as
// the clinical layer's "clinician" or a property layer's "manager".
type Words struct {
	Host string // lower case, as in "Your host will let you in."
}

// NeutralWords are the words of a build with no industry layer.
var NeutralWords = Words{Host: "host"}

var wordRE = regexp.MustCompile(`^[a-z][a-z ]{0,29}$`)

// Valid reports whether every word is 1 to 30 lower-case letters or spaces,
// starting with a letter.
func (w Words) Valid() bool { return wordRE.MatchString(w.Host) }
