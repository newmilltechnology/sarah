package neutral

import (
	"testing"

	"newmill-platform/internal/build"
)

// The neutral build is the neutral product on the Lite core. Its modules,
// tables and linked packages are checked with the other assemblies'
// (internal/assembly).
func TestNeutralProfile(t *testing.T) {
	if Profile() != build.Neutral || Full() {
		t.Fatalf("neutral: profile %q, full %v", Profile(), Full())
	}
	tags := Tags()
	if len(tags) < 3 || tags[0] != "assembly" || tags[1] != "a_neutral" {
		t.Fatalf("neutral tags %v", tags)
	}
}
