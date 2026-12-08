package swimschool

import (
	"testing"

	"newmill-platform/internal/build"
	"newmill-platform/internal/module"
)

// The swim school build is its own product on the Lite core, and carries
// the swim layer. Its modules, tables and linked packages are checked
// with the other assemblies' (internal/assembly).
func TestSwimSchool(t *testing.T) {
	if Profile() != build.SwimSchool || Full() {
		t.Fatalf("profile %q full %v", Profile(), Full())
	}
	for _, m := range []string{"swim", "customers", "portal", "scheduling", "forms", "payments"} {
		if !module.Has(Modules(), m) {
			t.Errorf("no %s module", m)
		}
	}
	if tags := Tags(); len(tags) < 2 || tags[0] != "assembly" || tags[1] != "a_swimschool" {
		t.Fatalf("tags %v", tags)
	}
}
