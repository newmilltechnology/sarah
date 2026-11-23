package reporting

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Reporting reads nothing itself: it imports no feature module, no
// database driver and no store, so every report goes through the owning
// module's service. Tests are left out.
func TestImportsStayNeutral(t *testing.T) {
	allowed := map[string]bool{
		"newmill-platform/internal/apihttp":           true,
		"newmill-platform/internal/audit":             true,
		"newmill-platform/internal/authz":             true,
		"newmill-platform/internal/phiguard":          true,
		"newmill-platform/internal/settings":          true,
		"newmill-platform/internal/switches":          true,
		"newmill-platform/internal/modules/reporting": true,
	}
	for _, dir := range []string{".", "reporthttp"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no files in %s", dir)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			file, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if strings.Contains(p, ".") && !strings.HasPrefix(p, "newmill-platform/") {
					t.Errorf("%s imports %s (outside module)", f, p)
				}
				if strings.HasPrefix(p, "newmill-platform/") && !allowed[p] {
					t.Errorf("%s imports %s", f, p)
				}
				if p == "database/sql" {
					t.Errorf("%s imports database/sql", f)
				}
			}
		}
	}
}
