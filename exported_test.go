package niwa

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Checkout is the folder the tests start in, which holds this package's source.
var Checkout = func() string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return dir
}()

// ExportedCalls names the functions this package exports, methods left out,
// sorted.
func ExportedCalls(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(Checkout, "*.go"))
	must(t, err)
	var names []string
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(gotoken.NewFileSet(), p, nil, parser.SkipObjectResolution)
		must(t, err)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.IsExported() {
				names = append(names, fn.Name.Name)
			}
		}
	}
	slices.Sort(names)
	return names
}

// overlapsEvery fails the test unless overlapped names every exported call.
func overlapsEvery(t *testing.T, overlapped []string) {
	t.Helper()
	slices.Sort(overlapped)
	if want := ExportedCalls(t); !slices.Equal(overlapped, want) {
		t.Errorf("the test overlaps the calls %q, and the package exports %q", overlapped, want)
	}
}
