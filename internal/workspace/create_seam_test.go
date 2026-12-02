package workspace

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Create is exactly CreateWith with its own arguments, in order, and a
// CreateOptions literal with no fields set, so every caller of Create runs
// the pipeline's default path.
func TestCreateIsCreateWithZeroOptions(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "apply.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var create *ast.FuncDecl
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "Create" {
			create = fn
		}
	}
	if create == nil {
		t.Fatal("apply.go has no Create method")
	}

	var params []string
	for _, field := range create.Type.Params.List {
		for _, n := range field.Names {
			params = append(params, n.Name)
		}
	}

	var calls []*ast.CallExpr
	ast.Inspect(create.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "CreateWith" {
				calls = append(calls, call)
			}
		}
		return true
	})
	if len(calls) != 1 {
		t.Fatalf("Create calls CreateWith %d times, want once", len(calls))
	}
	args := calls[0].Args
	if len(args) != len(params)+1 {
		t.Fatalf("CreateWith gets %d arguments, want Create's %d and the options", len(args), len(params))
	}
	for i, p := range params {
		if id, ok := args[i].(*ast.Ident); !ok || id.Name != p {
			t.Errorf("argument %d isn't Create's %s", i, p)
		}
	}
	lit, ok := args[len(args)-1].(*ast.CompositeLit)
	if !ok {
		t.Fatal("the options argument isn't a literal")
	}
	if typ, ok := lit.Type.(*ast.Ident); !ok || typ.Name != "CreateOptions" || len(lit.Elts) != 0 {
		t.Error("the options argument isn't CreateOptions{}")
	}
}
