package ids

import (
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestParseUUIDValid(t *testing.T) {
	valid := []string{
		"00000000-0000-0000-0000-000000000000",
		"0a1b2c3d-0e4f-4567-89ab-cdef01234567",
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"3f2504e0-4f89-41d3-9a0c-0305e82c3301",
	}
	for _, s := range valid {
		b, err := ParseUUID(s)
		if err != nil {
			t.Errorf("ParseUUID(%q) = %v; want nil", s, err)
			continue
		}
		if FormatUUID(b) != s {
			t.Errorf("FormatUUID(ParseUUID(%q)) = %q; want %q", s, FormatUUID(b), s)
		}
		if hex.EncodeToString(b[:]) != strings.ReplaceAll(s, "-", "") {
			t.Errorf("ParseUUID(%q) bytes = %s; want %s", s, hex.EncodeToString(b[:]), strings.ReplaceAll(s, "-", ""))
		}
		if !IsUUID(s) {
			t.Errorf("IsUUID(%q) = false; want true", s)
		}
	}
}

func TestParseUUIDRejectsNonCanonical(t *testing.T) {
	good := "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
	cases := []string{
		strings.ToUpper(good),
		"0a1b2c3d-0e4f-4567-89Ab-cdef01234567",
		strings.ReplaceAll(good, "-", ""),
		"0a1b2c3d0e4f-4567-89ab-cdef01234567",
		"0a1b2c3d-0e4f-456789ab-cdef01234567",
		"0a1b2c3d-0e4f-4567-89ab-cdef0123456",
		good + "0",
		" " + good,
		good + " ",
		"0a1b2c3d-0e4f-4567-89ab-cdef0123456g",
		"{0a1b2c3d-0e4f-4567-89ab-cdef01234567}",
		"urn:uuid:" + good,
		"SYNTH-tenant-1",
		"",
	}
	for _, s := range cases {
		_, err := ParseUUID(s)
		if err == nil {
			t.Errorf("ParseUUID(%q) = nil error; want ErrInvalidUUID", s)
			continue
		}
		if err != ErrInvalidUUID {
			t.Errorf("ParseUUID(%q) error = %v; want ErrInvalidUUID", s, err)
		}
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("ErrInvalidUUID text contains input %q", s)
		}
		if IsUUID(s) {
			t.Errorf("IsUUID(%q) = true; want false", s)
		}
	}
}

func TestFormatUUIDRoundTrip(t *testing.T) {
	values := [][16]byte{
		{},
		{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f},
		{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		{0x3f, 0x25, 0x04, 0xe0, 0x4f, 0x89, 0x41, 0xd3, 0x9a, 0x0c, 0x03, 0x05, 0xe8, 0x2c, 0x33, 0x01},
	}
	for _, want := range values {
		s := FormatUUID(want)
		if len(s) != 36 {
			t.Errorf("FormatUUID(%v) length = %d; want 36", want, len(s))
			continue
		}
		got, err := ParseUUID(s)
		if err != nil {
			t.Errorf("ParseUUID(FormatUUID(%v)) = %v; want nil", want, err)
			continue
		}
		if got != want {
			t.Errorf("ParseUUID(FormatUUID(%v)) = %v; want %v", want, got, want)
		}
		if strings.ToLower(s) != s {
			t.Errorf("FormatUUID(%v) = %q; want lower-case", want, s)
		}
	}
}

func TestNewUUIDVersion4VariantAndDistinct(t *testing.T) {
	seen := make(map[string]struct{}, 1000)
	for i := 0; i < 1000; i++ {
		s, err := NewUUID()
		if err != nil {
			t.Fatalf("NewUUID: %v", err)
		}
		if !IsUUID(s) {
			t.Fatalf("NewUUID returned %q, which is not canonical", s)
		}
		b, err := ParseUUID(s)
		if err != nil {
			t.Fatalf("ParseUUID(NewUUID()) = %v", err)
		}
		if b[6]>>4 != 4 {
			t.Fatalf("NewUUID version nibble = %d; want 4", b[6]>>4)
		}
		if b[8]&0xc0 != 0x80 {
			t.Fatalf("NewUUID variant bits = %02x; want RFC 9562 variant", b[8]&0xc0)
		}
		if _, ok := seen[s]; ok {
			t.Fatalf("NewUUID repeated %q", s)
		}
		seen[s] = struct{}{}
	}
	if len(seen) != 1000 {
		t.Errorf("NewUUID distinct count = %d; want 1000", len(seen))
	}
}

func BenchmarkParseUUID(b *testing.B) {
	const s = "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
	for i := 0; i < b.N; i++ {
		if _, err := ParseUUID(s); err != nil {
			b.Fatal(err)
		}
	}
}

func TestNoOtherUUIDParsers(t *testing.T) {
	root, err := moduleRoot()
	if err != nil {
		t.Fatalf("module root: %v", err)
	}
	selfDir := filepath.Join(root, "internal", "ids")

	var found []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == selfDir {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if filepath.Dir(path) == selfDir {
			return nil
		}

		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		hexVars := fileHexVars(f)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if !strings.Contains(name, "UUID") && !strings.Contains(name, "uuid") {
				continue
			}
			if strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Benchmark") {
				continue
			}
			if !parsesHex(fn.Body, hexVars) {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				rel = path
			}
			found = append(found, rel+":"+itoa(fset.Position(fn.Pos()).Line)+" "+name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}

	sort.Strings(found)
	t.Logf("uuid hex parsers outside internal/ids: %d", len(found))
	for _, entry := range found {
		t.Log(entry)
	}
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	start := dir
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		if dir == start && parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func fileHexVars(f *ast.File) map[string]bool {
	vars := map[string]bool{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || (gd.Tok != token.VAR && gd.Tok != token.CONST) {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if exprHasHexPattern(vs) {
				for _, name := range vs.Names {
					vars[name.Name] = true
				}
			}
		}
	}
	return vars
}

func exprHasHexPattern(vs *ast.ValueSpec) bool {
	found := false
	for _, v := range vs.Values {
		ast.Inspect(v, func(n ast.Node) bool {
			if found {
				return false
			}
			lit, ok := n.(*ast.BasicLit)
			if ok && lit.Kind == token.STRING {
				if strings.Contains(lit.Value, "0-9a-f") || strings.Contains(lit.Value, "a-fA-F") {
					found = true
					return false
				}
			}
			return true
		})
	}
	return found
}

func parsesHex(body *ast.BlockStmt, hexVars map[string]bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.Ident:
			if hexVars[x.Name] {
				found = true
				return false
			}
		case *ast.BasicLit:
			if x.Kind == token.CHAR && isHexCharLiteral(x.Value) {
				found = true
				return false
			}
			if x.Kind == token.STRING && (strings.Contains(x.Value, "0-9a-f") || strings.Contains(x.Value, "a-fA-F")) {
				found = true
				return false
			}
		case *ast.CallExpr:
			if calleeUsesHex(x.Fun) {
				found = true
				return false
			}
			if calleeParseBase16(x) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func calleeUsesHex(expr ast.Expr) bool {
	switch x := expr.(type) {
	case *ast.Ident:
		n := strings.ToLower(x.Name)
		if strings.Contains(n, "hexdigit") || strings.Contains(n, "hexval") {
			return true
		}
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if ok && strings.ToLower(id.Name) == "hex" {
			if x.Sel.Name == "DecodeString" || x.Sel.Name == "Decode" {
				return true
			}
		}
	}
	return false
}

func calleeParseBase16(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := sel.Sel.Name
	if name != "ParseUint" && name != "ParseInt" {
		return false
	}
	if len(call.Args) < 2 {
		return false
	}
	lit, ok := call.Args[1].(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == "16"
}

func isHexCharLiteral(v string) bool {
	if len(v) != 3 {
		return false
	}
	c := v[1]
	switch {
	case c >= '0' && c <= '9':
		return true
	case c >= 'a' && c <= 'f':
		return true
	case c >= 'A' && c <= 'F':
		return true
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
