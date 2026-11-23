package ai

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The ai module reads nothing of another module itself: it imports no
// feature module and no store but its own, and only aipg imports a
// database driver. Every record goes through the owning module's service,
// in the action's Input. Tests are left out.
func TestImportsStayNeutral(t *testing.T) {
	core := map[string]bool{
		"newmill-platform/internal/apihttp":    true,
		"newmill-platform/internal/audit":      true,
		"newmill-platform/internal/authz":      true,
		"newmill-platform/internal/fieldcrypt": true,
		"newmill-platform/internal/ids":        true,
		"newmill-platform/internal/phiguard":   true,
		"newmill-platform/internal/server":     true,
		"newmill-platform/internal/settings":   true,
		"newmill-platform/internal/switches":   true,
		"newmill-platform/internal/modules/ai": true,
	}
	extra := map[string]map[string]bool{
		"aipg": {"newmill-platform/internal/tenancy": true, "github.com/jackc/pgx/v5": true},
	}
	for _, dir := range []string{".", "aihttp", "aipg", "llamacpp", "aimigrations", "storetest"} {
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
				ok := core[p] || extra[dir][p] || !strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && !strings.HasPrefix(p, "newmill-platform/")
				if !ok {
					t.Errorf("%s imports %s", f, p)
				}
				if p == "database/sql" || (dir != "aipg" && strings.Contains(p, "pgx")) {
					t.Errorf("%s imports %s", f, p)
				}
				if strings.HasPrefix(p, "newmill-platform/internal/modules/") && !strings.HasPrefix(p, "newmill-platform/internal/modules/ai") {
					t.Errorf("%s imports another module: %s", f, p)
				}
			}
		}
	}
}
