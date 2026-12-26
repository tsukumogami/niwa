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

// trialCalls start a session a program holds, and are a trial. The guide
// promises neither that several goroutines may make them at once nor that they
// only read, so the tests that hold the other calls to that leave them out.
// They have tests of their own.
var trialCalls = []string{"ComposeLaunch", "ComposeResume", "ConfirmHooks", "EndHold", "PrepareInstance", "RegisterSession"}

// callsButTheTrials is ExportedCalls without trialCalls.
func callsButTheTrials(t *testing.T) []string {
	t.Helper()
	names := ExportedCalls(t)
	for _, trial := range trialCalls {
		i := slices.Index(names, trial)
		if i < 0 {
			t.Fatalf("trialCalls names %s, which the package doesn't export", trial)
		}
		names = slices.Delete(names, i, i+1)
	}
	return names
}

// overlapsEvery fails the test unless overlapped names every exported call but
// the trial's.
func overlapsEvery(t *testing.T, overlapped []string) {
	t.Helper()
	slices.Sort(overlapped)
	if want := callsButTheTrials(t); !slices.Equal(overlapped, want) {
		t.Errorf("the test overlaps the calls %q, and the package exports %q", overlapped, want)
	}
}
