package niwa

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ExportedCalls names the functions this package exports, methods left out,
// sorted.
func ExportedCalls(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob("*.go")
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

// overlapsNone is the exported calls that no other call has to run beside.
// PrepareInstance makes an instance, and the others answer from what's there.
var overlapsNone = []string{"PrepareInstance"}

// overlapsEvery fails the test unless overlapped names every exported call but
// those in overlapsNone.
func overlapsEvery(t *testing.T, overlapped []string) {
	t.Helper()
	slices.Sort(overlapped)
	want := slices.DeleteFunc(ExportedCalls(t), func(name string) bool { return slices.Contains(overlapsNone, name) })
	if !slices.Equal(overlapped, want) {
		t.Errorf("the test overlaps the calls %q, and the package exports %q beside those that need none", overlapped, want)
	}
}
