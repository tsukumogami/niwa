package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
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

// The paths that provision an instance for niwa create, init, reset, the
// SessionStart hook and dispatch (and watch and resume, which share the hook's
// provisioner) create with one option and no other: KeepOnFailure, without
// which a failed create couldn't tell whether a setup script left work behind.
// Of the commands, only niwa workspace make passes others; it has none of its
// repositories' setup scripts run.
func TestProvisioningCreatesWithKeepOnFailureAlone(t *testing.T) {
	if create := applierCallers(t, "Create"); len(create) != 0 {
		t.Errorf("applier.Create, which has no KeepOnFailure, is called from %v", create)
	}

	with := applierCallers(t, "CreateWith")
	want := map[string]string{
		"runCreate":           "create.go",
		"runReset":            "reset.go",
		"defaultRunBootstrap": "init.go",
		"runClaimedMake":      "workspace_make.go",
		"Instance":            "../provision/provision.go",
	}
	if !maps.Equal(with, want) {
		t.Errorf("applier.CreateWith is called from %v, want %v", with, want)
	}
	keepAlone := map[string]int{"create.go": 0, "reset.go": 0, "init.go": 0, "instance_from_hook.go": 0}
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
					if sel, ok := to.(*ast.SelectorExpr); ok && slices.Contains([]string{"PendingMarker", "RemoveOnFailure", "RecordAsWritten", "KeepOnFailure", "Create", "Collect"}, sel.Sel.Name) {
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
				_, alone := keepAlone[name]
				keep := false
				for _, elt := range lit.Elts {
					kv, _ := elt.(*ast.KeyValueExpr)
					if kv == nil {
						t.Errorf("%s: a CreateOptions without field names", name)
						continue
					}
					key, ok := kv.Key.(*ast.Ident)
					if !ok {
						continue
					}
					if key.Name == "PendingMarker" || key.Name == "RemoveOnFailure" || key.Name == "RecordAsWritten" {
						t.Errorf("%s sets CreateOptions.%s, which no command does", name, key.Name)
					}
					if alone && key.Name != "KeepOnFailure" {
						t.Errorf("%s sets CreateOptions.%s; it creates with KeepOnFailure alone", name, key.Name)
					}
					keep = keep || key.Name == "KeepOnFailure"
				}
				if alone {
					keepAlone[name]++
					if !keep {
						t.Errorf("%s builds a CreateOptions without KeepOnFailure", name)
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
				key, _ := kv.Key.(*ast.Ident)
				if key == nil {
					continue
				}
				if key.Name == "Collect" {
					t.Errorf("%s passes Collect to provision.Instance; a command prints its warnings", name)
				}
				if key.Name == "Create" {
					// A CreateOptions literal, so that the check above reads it.
					create, ok := kv.Value.(*ast.CompositeLit)
					if !ok {
						t.Errorf("%s passes provision.Instance a Create that isn't written out there", name)
						continue
					}
					if sel, ok := create.Type.(*ast.SelectorExpr); !ok || sel.Sel.Name != "CreateOptions" {
						t.Errorf("%s passes provision.Instance a Create that isn't a CreateOptions literal", name)
					}
				}
			}
			return true
		})
	}
	if literals == 0 {
		t.Error("no command builds a provision.Options, so nothing was checked")
	}
	for name, n := range keepAlone {
		if n != 1 {
			t.Errorf("%s builds %d CreateOptions, want the one with KeepOnFailure", name, n)
		}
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
