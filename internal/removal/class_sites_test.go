package removal

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryCheckSiteSetsItsClass fails on a Check built anywhere in the
// package without a Class. Only the site that read or found knows whether a
// keep is an item held or a check that couldn't run, so a site that leaves it
// out would let a failed check read as a finding.
func TestEveryCheckSiteSetsItsClass(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	sites := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || len(lit.Elts) == 0 {
				return true
			}
			switch ty := lit.Type.(type) {
			case *ast.Ident:
				if ty.Name == "Check" {
					checkClass(t, fset, lit, &sites)
				}
			case *ast.ArrayType:
				// []Check{{...}}: each element's type is elided.
				if id, ok := ty.Elt.(*ast.Ident); ok && id.Name == "Check" {
					for _, el := range lit.Elts {
						if inner, ok := el.(*ast.CompositeLit); ok && inner.Type == nil {
							checkClass(t, fset, inner, &sites)
						}
					}
				}
			}
			return true
		})
	}
	if sites < 30 {
		t.Fatalf("found only %d check sites; the scan lost its way", sites)
	}
}

func checkClass(t *testing.T, fset *token.FileSet, lit *ast.CompositeLit, sites *int) {
	t.Helper()
	*sites++
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Class" {
				return
			}
		}
	}
	t.Errorf("%s: a Check is built with no Class", fset.Position(lit.Pos()))
}
