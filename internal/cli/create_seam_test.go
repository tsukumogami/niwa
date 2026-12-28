package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"testing"
)

// applierCallers maps each function in the non-test files of the package and its engines that
// calls applier.<method> to the file it is in.
func applierCallers(t *testing.T, method string) map[string]string {
	t.Helper()
	callers := map[string]string{}
	for _, name := range commandSources(t) {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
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
					callers[fn.Name.Name] = name
				}
				return true
			})
		}
	}
	return callers
}

// The paths that provision an instance for niwa create, the SessionStart
// hook and dispatch (and watch and resume, which share the hook's
// provisioner) create with zero options: niwa create through Create,
// the others through provision.Instance, whose Create options no command
// sets. Of the commands, only niwa workspace make passes options.
func TestProvisioningGoesThroughCreateWithZeroOptions(t *testing.T) {
	create := applierCallers(t, "Create")
	for fn, file := range map[string]string{
		"runCreate": "create.go",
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
	if len(with) != 2 || with["runClaimedMake"] != "workspace_make.go" || with["Instance"] != "../provision/provision.go" {
		t.Errorf("applier.CreateWith is called from %v, want only runClaimedMake in workspace_make.go and Instance in provision.go", names)
	}
	literals := 0
	for _, name := range commandSources(t) {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			// Nor does a command set one after the literal.
			if set, ok := n.(*ast.AssignStmt); ok {
				for _, to := range set.Lhs {
					if sel, ok := to.(*ast.SelectorExpr); ok && slices.Contains([]string{"PendingMarker", "RemoveOnFailure", "KeepOnFailure", "RecordAsWritten", "Create", "Collect"}, sel.Sel.Name) {
						t.Errorf("%s assigns %s, which no command sets", name, sel.Sel.Name)
					}
				}
			}
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := lit.Type.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "CreateOptions" {
				for _, elt := range lit.Elts {
					kv, _ := elt.(*ast.KeyValueExpr)
					if kv == nil {
						t.Errorf("%s: a CreateOptions without field names", name)
						continue
					}
					if key, ok := kv.Key.(*ast.Ident); ok && (key.Name == "PendingMarker" || key.Name == "RemoveOnFailure" || key.Name == "KeepOnFailure" || key.Name == "RecordAsWritten") {
						t.Errorf("%s sets CreateOptions.%s, which no command does", name, key.Name)
					}
				}
			}
			if !ok || sel.Sel.Name != "Options" {
				return true
			}
			if pkg, isIdent := sel.X.(*ast.Ident); !isIdent || pkg.Name != "provision" {
				return true
			}
			literals++
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					t.Errorf("%s: a provision.Options without field names", name)
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && (key.Name == "Create" || key.Name == "Collect") {
					t.Errorf("%s passes %s to provision.Instance; a command creates with zero options and prints its warnings", name, key.Name)
				}
			}
			return true
		})
	}
	if literals == 0 {
		t.Error("no command builds a provision.Options, so nothing was checked")
	}

	// niwa workspace retry clones into an instance that exists; it never
	// creates one, so it reaches the pipeline through RetryRepo alone.
	retry := applierCallers(t, "RetryRepo")
	if len(retry) != 1 || retry["runRetryClone"] != "workspace_retry.go" {
		t.Errorf("applier.RetryRepo is called from %v, want only runRetryClone in workspace_retry.go", retry)
	}

	// The hook and dispatch reach provision.Instance through these two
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
	reaches := false // whether provisionHere calls provision.Instance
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
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Instance" && d.Name.Name == "provisionHere" {
						reaches = true
					}
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "provisionHere" {
						callsProvision[d.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	if !reaches {
		t.Error("provisionHere doesn't call provision.Instance")
	}
	for v, fn := range wantVars {
		if gotVars[v] != fn {
			t.Errorf("%s = %q, want %s", v, gotVars[v], fn)
		}
		if !callsProvision[fn] {
			t.Errorf("%s doesn't call provisionHere", fn)
		}
	}
}
