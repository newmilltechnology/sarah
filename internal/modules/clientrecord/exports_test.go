package clientrecord

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoExportedDeleteIdentifier holds the rule that this package never deletes
// a client record: no exported function, method, type, constant or variable of
// the package may be named after deleting one. Records are archived and kept
// for the retention period instead.
func TestNoExportedDeleteIdentifier(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob(*.go): %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no non-test package files found to inspect")
	}
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", path, err)
		}
		checked++
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if token.IsExported(d.Name.Name) {
					checkName(t, path, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						checkName(t, path, s.Name.Name)
					case *ast.ValueSpec:
						for _, name := range s.Names {
							checkName(t, path, name.Name)
						}
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("only test files in this package directory")
	}
	if _, err := os.Stat("clientrecord.go"); err != nil {
		t.Errorf("clientrecord.go is missing: %v", err)
	}
}

func checkName(t *testing.T, path, name string) {
	t.Helper()
	if strings.Contains(strings.ToLower(name), "delete") {
		t.Errorf("%s exports %q, which is named after deleting a record; this module archives records and keeps them, it never deletes one", path, name)
	}
}
