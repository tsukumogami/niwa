package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// applierCallers maps each function in the package's non-test files that
// calls applier.<method> to the file it is in.
func applierCallers(t *testing.T, method string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	callers := map[string]string{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", e.Name(), err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != method {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "applier" {
					callers[fn.Name.Name] = e.Name()
				}
				return true
			})
		}
	}
	return callers
}

// The paths that provision an instance for niwa create, the SessionStart
// hook and dispatch (and watch, the reaper and resume, which share the
// hook's provisioner) go through Create, which is CreateWith with zero
// options. Only niwa workspace make passes options.
func TestProvisioningGoesThroughCreateWithZeroOptions(t *testing.T) {
	create := applierCallers(t, "Create")
	for fn, file := range map[string]string{
		"runCreate":         "create.go",
		"provisionInstance": "instance_from_hook.go",
	} {
		if create[fn] != file {
			t.Errorf("%s in %s doesn't call applier.Create (callers: %v)", fn, file, create)
		}
	}

	with := applierCallers(t, "CreateWith")
	var names []string
	for fn, file := range with {
		names = append(names, fn+" in "+file)
	}
	sort.Strings(names)
	if len(with) != 1 || with["runClaimedMake"] != "workspace_make.go" {
		t.Errorf("applier.CreateWith is called from %v, want only runClaimedMake in workspace_make.go", names)
	}

	// niwa workspace retry clones into an instance that exists; it never
	// creates one, so it reaches the pipeline through RetryRepo alone.
	retry := applierCallers(t, "RetryRepo")
	if len(retry) != 1 || retry["runRetryClone"] != "workspace_retry.go" {
		t.Errorf("applier.RetryRepo is called from %v, want only runRetryClone in workspace_retry.go", retry)
	}

	// The hook and dispatch reach provisionInstance through these two
	// variables; a production value that bypassed it would bypass Create.
	f, err := parser.ParseFile(token.NewFileSet(), "instance_from_hook.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantVars := map[string]string{
		"provisionInstanceFunc":      "realProvisionInstance",
		"provisionInstanceNamedFunc": "realProvisionInstanceNamed",
	}
	gotVars := map[string]string{}
	callsProvision := map[string]bool{}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
					continue
				}
				if id, ok := vs.Values[0].(*ast.Ident); ok {
					gotVars[vs.Names[0].Name] = id.Name
				}
			}
		case *ast.FuncDecl:
			if d.Body == nil {
				continue
			}
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "provisionInstance" {
						callsProvision[d.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	for v, fn := range wantVars {
		if gotVars[v] != fn {
			t.Errorf("%s = %q, want %s", v, gotVars[v], fn)
		}
		if !callsProvision[fn] {
			t.Errorf("%s doesn't call provisionInstance", fn)
		}
	}
}
