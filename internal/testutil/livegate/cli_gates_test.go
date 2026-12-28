package livegate

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// cliDecisionTest calls Decide with made-up environments to pin its answers.
// It is the one internal/cli test that calls Decide without being a gate.
const cliDecisionTest = "TestLiveGateRunDecision"

// TestCLIGateHintsRunTheirOwnGate reads every live gate in internal/cli from
// its source and checks that the command its skip hint gives runs that gate:
// the -run pattern matches the gate's test and no other test of the package,
// and a gate in a file behind a build tag has the tag in its command. It
// parses the files instead of running the gates, so it covers the tagged ones
// and can't start one.
func TestCLIGateHintsRunTheirOwnGate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "cli", "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	type gate struct {
		file, test, tag string
		arg             ast.Expr
	}
	var gates []gate
	var tests []string
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		pkg := livegateImport(f)
		for _, decl := range f.Decls {
			fn, isFunc := decl.(*ast.FuncDecl)
			name := ""
			if isFunc && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				name = fn.Name.Name
				tests = append(tests, name)
			}
			if pkg == "" || name == cliDecisionTest {
				continue
			}
			// Decide counts as a gate only when a test function calls it
			// itself: in a helper, or a closure whose t may be a subtest's,
			// t.Name() isn't the name of the gate's test.
			var visit func(n ast.Node, test string)
			visit = func(n ast.Node, test string) {
				ast.Inspect(n, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.FuncLit:
						visit(n.Body, "")
						return false
					case *ast.CallExpr:
						if test != "" && len(n.Args) == 3 && isDecide(n.Fun, pkg) {
							gates = append(gates, gate{filepath.Base(path), test, buildTag(t, f), n.Args[2]})
							return false
						}
					case *ast.SelectorExpr:
						if isDecide(n, pkg) {
							t.Errorf("%s: call Decide directly in the gate's own test function, so its hint can name that test", fset.Position(n.Pos()))
						}
					}
					return true
				})
			}
			visit(decl, name)
		}
	}
	if len(gates) == 0 {
		t.Fatal("found no live gate in internal/cli; this test no longer reads what it checks")
	}

	runFlag := regexp.MustCompile(` -run '([^']*)'`)
	for _, g := range gates {
		t.Run(g.test, func(t *testing.T) {
			name, ok := gateArg(g.arg, g.test)
			if !ok {
				t.Fatalf("%s: can't read which gate %s passes to Decide; pass t.Name()", g.file, g.test)
			}
			hint := RunCommand(name)
			m := runFlag.FindStringSubmatch(hint)
			if m == nil {
				t.Fatalf("%s: the hint of %s has no -run pattern: %s", g.file, g.test, hint)
			}
			pattern, err := regexp.Compile(m[1])
			if err != nil {
				t.Fatalf("%s: the hint of %s has a bad -run pattern: %v", g.file, g.test, err)
			}
			var runs []string
			for _, name := range tests {
				if pattern.MatchString(name) {
					runs = append(runs, name)
				}
			}
			if !slices.Equal(runs, []string{g.test}) {
				t.Errorf("%s: the hint of %s runs %v, want only %s: %s", g.file, g.test, runs, g.test, hint)
			}
			if !strings.Contains(hint, "go test ") || !strings.Contains(hint, " ./internal/cli/ ") {
				t.Errorf("%s: the hint of %s doesn't run internal/cli's tests: %s", g.file, g.test, hint)
			}
			if tagged := strings.Contains(hint, " -tags "); tagged != (g.tag != "") || !strings.Contains(hint, g.tag) {
				t.Errorf("%s: %s is built with %q, and its hint doesn't match that: %s", g.file, g.test, g.tag, hint)
			}
		})
	}
}

// livegateImport is the name f imports this package under, or "".
func livegateImport(f *ast.File) string {
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); strings.HasSuffix(path, "/internal/testutil/livegate") {
			if imp.Name != nil {
				return imp.Name.Name
			}
			return "livegate"
		}
	}
	return ""
}

// buildTag is the go test flag that builds f, "-tags live" say, or "" when f
// has no build constraint. A constraint that isn't one plain tag fails the
// test: it needs a person to say which flag builds the file.
func buildTag(t *testing.T, f *ast.File) string {
	t.Helper()
	for _, group := range f.Comments {
		for _, c := range group.List {
			if c.Pos() > f.Package || !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			tag, ok := expr.(*constraint.TagExpr)
			if err != nil || !ok {
				t.Fatalf("can't tell which flag builds a gate's file from %q (%v)", c.Text, err)
			}
			return "-tags " + tag.Tag
		}
	}
	return ""
}

// gateArg is the gate a Decide call in test names: its own name for
// t.Name(), a string literal's text, or a Pkg constant's package.
func gateArg(arg ast.Expr, test string) (string, bool) {
	switch a := arg.(type) {
	case *ast.CallExpr:
		if sel, ok := a.Fun.(*ast.SelectorExpr); ok && isIdent(sel.X, "t") && sel.Sel.Name == "Name" {
			return test, true
		}
	case *ast.BasicLit:
		s, err := strconv.Unquote(a.Value)
		return s, err == nil
	case *ast.SelectorExpr:
		if pkg, ok := strings.CutPrefix(a.Sel.Name, "Pkg"); ok {
			return strings.ToLower(pkg), true
		}
	}
	return "", false
}

// isDecide reports whether e is this package's Decide, imported as pkg.
func isDecide(e ast.Expr, pkg string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && isIdent(sel.X, pkg) && sel.Sel.Name == "Decide"
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
