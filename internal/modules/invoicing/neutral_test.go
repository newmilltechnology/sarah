package invoicing

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The module is neutral: no industry words in its code or tables, and no
// import of another module but payments (plan v2).
func TestNeutralWordsAndImports(t *testing.T) {
	words := regexp.MustCompile(`(?i)\b(patient|clinic|clinician|therapy|therapist|diagnos\w*|treatment|tenant_unit|lease|rent|resident|appointment|session_fee|psychotherap\w*)\b`)
	imports := regexp.MustCompile(`"newmill-platform/internal/modules/([a-z]+)`)
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".sql") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if m := words.Find(b); m != nil {
			t.Errorf("%s: industry word %q", path, m)
		}
		for _, m := range imports.FindAllSubmatch(b, -1) {
			if mod := string(m[1]); mod != "invoicing" && mod != "payments" {
				t.Errorf("%s imports module %s", path, mod)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
