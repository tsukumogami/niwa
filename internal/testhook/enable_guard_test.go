package testhook

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// functionalFiles parses this package's sources that are built only with the
// niwa_functional tag, tests left out.
func functionalFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	names, err := filepath.Glob("*_functional.go")
	if err != nil || len(names) == 0 {
		t.Fatalf("no functional source found (%v)", err)
	}
	files := map[string]*ast.File{}
	for _, name := range names {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
	}
	return files
}

// hookFuncs lists the exported functions of the functional build other than
// Enable: the hooks.
func hookFuncs(t *testing.T) []string {
	t.Helper()
	var hooks []string
	for _, f := range functionalFiles(t) {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.IsExported() && fn.Name.Name != "Enable" {
				hooks = append(hooks, fn.Name.Name)
			}
		}
	}
	slices.Sort(hooks)
	return hooks
}

// TestGuard_HooksReadVariablesThroughTheSwitch keeps os.Getenv and
// os.LookupEnv out of the functional files, where one would answer with the
// switch off. The two in getenv and lookupenv themselves are the exception.
func TestGuard_HooksReadVariablesThroughTheSwitch(t *testing.T) {
	for name, f := range functionalFiles(t) {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && name == "enable_functional.go" && (fn.Name.Name == "getenv" || fn.Name.Name == "lookupenv") {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv") {
					t.Errorf("%s calls os.%s; read a hook's variable with getenv or lookupenv", name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}

// TestGuard_OnlyTheCommandEnablesTheHooks holds Enable to its one caller: a
// file of internal/cli, which the library never imports, built only with the
// niwa_functional tag.
func TestGuard_OnlyTheCommandEnablesTheHooks(t *testing.T) {
	root := moduleRoot(t)
	var callers []string
	for _, path := range goFiles(t, root) {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), "internal/testhook") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, hook := importNames(f)
		if hook == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Enable" {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == hook {
				rel, _ := filepath.Rel(root, path)
				callers = append(callers, filepath.ToSlash(rel))
				if inReleaseBuild(buildConstraint(t, path, src)) {
					t.Errorf("%s enables the test hooks and is built without the niwa_functional tag", rel)
				}
			}
			return true
		})
	}
	if want := []string{"internal/cli/testhook_functional.go"}; !slices.Equal(callers, want) {
		t.Errorf("testhook.Enable is called in %q, want only %q", callers, want)
	}
}
