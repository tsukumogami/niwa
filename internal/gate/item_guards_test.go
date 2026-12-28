package gate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// Every item of the package is made with guards. Without them the session's
// record loses the steps of the whole call, and nothing reports it. The test
// reads the package's source, so an item no other test makes is found too.
//
// An item is made with &item{...} and names guards there, as a function
// written in place, so that a nil can't come in through a variable. An item
// whose rule is still empty needs them too: the rule can be set later. The one
// other way is a function that leaves guards out and whose every caller in the
// package sets them on the result, or only compares the result with nil.
//
// Some things pass unseen, among them a caller that sets guards on one branch
// only or before the item is made again, a function that makes an item without
// guards and returns another, and an item written without its type in a list of
// lists or in a list type with a name of its own.
func TestEveryItemNamesItsGuards(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	found := false
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
		found = found || f.Scope.Lookup("item") != nil
	}
	if !found {
		t.Fatal("the package has no type item: this test reads for that name and checks nothing without it")
	}
	for _, problem := range itemsWithoutGuards(fset, files) {
		t.Errorf("%s: write guards: func() []guard {...} inside &item{...}, or the step record loses the steps of the whole call", problem)
	}
}

// The reading finds the ways an item is likely to be made without guards.
func TestItemsWithoutGuardsAreFound(t *testing.T) {
	const (
		f      = "func() []guard { return nil }"
		set    = "func use() { it := mk(); it.guards = " + f + " }"
		forget = "func use() { it := mk(); it.guards = " + f + "; other := mk(); _ = other }"
		bare   = "func mk() *item { return &item{} }; "
	)
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"guards":                    {`func mk() *item { return &item{guards: ` + f + `} }`, 0},
		"guards from a parameter":   {`func mk(g func() []guard) *item { return &item{guards: g} }`, 1},
		"none":                      {`func mk() *item { return &item{rule: "r"} }`, 1},
		"nil":                       {`func mk() *item { return &item{rule: "r", guards: nil} }`, 1},
		"by position":               {`func mk() *item { return &item{f} }`, 1},
		"in a list":                 {`func mk() []*item { return []*item{{rule: "r"}, {guards: ` + f + `}} }`, 1},
		"in a map":                  {`func mk() map[string]*item { return map[string]*item{"a": {rule: "r"}} }`, 1},
		"outside a function":        {`var it = &item{rule: "r"}`, 1},
		"in a method":               {`func (p T) mk() *item { return &item{rule: "r"} }`, 1},
		"new":                       {`func mk() *item { return new(item) }`, 1},
		"a variable":                {`func mk() *item { var it item; return &it }`, 1},
		"values":                    {`func mk() []item { return make([]item, 1) }`, 2},
		"another name":              {`type alias = item`, 1},
		"taken away":                {`func mk(it *item) { it.guards = nil }`, 1},
		"set by the caller":         {bare + set, 0},
		"set in an if":              {bare + `func use() { if it := mk(); it != nil { it.guards = ` + f + ` } }`, 0},
		"compared with nil":         {bare + set + `; func is() bool { return mk() != nil }`, 0},
		"only compared with nil":    {bare + `func is() bool { return mk() != nil }`, 0},
		"one caller forgets":        {bare + forget, 1},
		"the caller passes it on":   {bare + `func use() []*item { return append(l, mk()) }`, 1},
		"the function passed on":    {bare + `var g = mk`, 1},
		"set on another variable":   {bare + `func use() { it := mk(); { it := x; it.guards = ` + f + ` }; _ = it }`, 1},
		"not made, only pointed to": {`func use(it *item, l []*item) *item { var x *item; return x }`, 0},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "src.go", "package gate\n"+c.src, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := itemsWithoutGuards(fset, []*ast.File{file}); len(got) != c.want {
			t.Errorf("%s: %d found, want %d: %q", name, len(got), c.want, got)
		}
	}
}

// itemsWithoutGuards lists the places in files that make an item without
// guards, or in a way this reading can't follow.
func itemsWithoutGuards(fset *token.FileSet, files []*ast.File) (problems []string) {
	report := func(n ast.Node, what string) {
		problems = append(problems, fset.Position(n.Pos()).String()+": "+what)
	}
	each := func(visit func(n ast.Node, stack []ast.Node)) {
		for _, f := range files {
			ast.PreorderStack(f, nil, func(n ast.Node, stack []ast.Node) bool {
				visit(n, stack)
				return true
			})
		}
	}

	// bare holds each function that makes an item without guards, and where.
	// A caller has to be found for it.
	bare, called := map[string]ast.Node{}, map[string]bool{}
	each(func(n ast.Node, stack []ast.Node) {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if !makesItem(n, stack) || namesGuards(n) {
				return
			}
			if fn := enclosing(stack); fn != nil && fn.Recv == nil {
				bare[fn.Name.Name] = n
				return
			}
			report(n, "an item without guards")
		case *ast.Ident:
			if n.Name != "item" || n.Obj != nil && n.Obj.Kind != ast.Typ {
				return
			}
			switch parent := stack[len(stack)-1].(type) {
			case *ast.StarExpr, *ast.CompositeLit, *ast.SelectorExpr, *ast.KeyValueExpr:
			case *ast.TypeSpec:
				if parent.Name != n {
					report(n, "another name for item, which this test can't follow")
				}
			default:
				report(n, "an item not made with &item{...}, which this test can't follow")
			}
		case *ast.AssignStmt:
			if sel, value := setsGuards(n); sel != nil && !isFunc(value) {
				report(n, "guards set to something other than a function written in place")
			}
		}
	})

	each(func(n ast.Node, stack []ast.Node) {
		id, ok := n.(*ast.Ident)
		if !ok || bare[id.Name] == nil {
			return
		}
		parent := stack[len(stack)-1]
		if fn, ok := parent.(*ast.FuncDecl); ok && fn.Name == id {
			return
		}
		called[id.Name] = true
		if call, ok := parent.(*ast.CallExpr); ok && call.Fun == id && guardsSetOn(call, stack[:len(stack)-1]) {
			return
		}
		report(n, id.Name+" makes an item without guards ("+fset.Position(bare[id.Name].Pos()).String()+"), and they aren't set on it here")
	})
	for name, n := range bare {
		if !called[name] {
			report(n, "an item without guards")
		}
	}
	return problems
}

// makesItem reports whether lit is an item, its type written on it or on the
// list or map it stands in.
func makesItem(lit *ast.CompositeLit, stack []ast.Node) bool {
	typ := lit.Type
	for i := len(stack) - 1; typ == nil && i >= 0; i-- {
		outer, ok := stack[i].(*ast.CompositeLit)
		if !ok {
			continue
		}
		switch t := outer.Type.(type) {
		case *ast.ArrayType:
			typ = t.Elt
		case *ast.MapType:
			typ = t.Value
		default:
			return false
		}
	}
	if p, ok := typ.(*ast.StarExpr); ok {
		typ = p.X
	}
	id, ok := typ.(*ast.Ident)
	return ok && id.Name == "item"
}

// namesGuards reports whether lit sets guards by name, to a function written
// in place.
func namesGuards(lit *ast.CompositeLit) bool {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "guards" {
				return isFunc(kv.Value)
			}
		}
	}
	return false
}

// guardsSetOn reports whether the function around call sets guards on the
// variable that takes the call's result, or whether the result is only
// compared with nil.
func guardsSetOn(call *ast.CallExpr, stack []ast.Node) bool {
	switch parent := stack[len(stack)-1].(type) {
	case *ast.BinaryExpr:
		return isNil(parent.X) || isNil(parent.Y)
	case *ast.AssignStmt:
		fn := enclosing(stack)
		result, ok := parent.Lhs[0].(*ast.Ident)
		if !ok || fn == nil || len(parent.Rhs) != 1 || result.Obj == nil {
			return false
		}
		set := false
		ast.Inspect(fn, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				if on, value := setsGuards(as); on != nil && on.Obj == result.Obj && isFunc(value) {
					set = true
				}
			}
			return true
		})
		return set
	}
	return false
}

// setsGuards gives the variable whose guards as sets, and the value.
func setsGuards(as *ast.AssignStmt) (on *ast.Ident, value ast.Expr) {
	if len(as.Lhs) != 1 || len(as.Rhs) != 1 {
		return nil, nil
	}
	sel, ok := as.Lhs[0].(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "guards" {
		return nil, nil
	}
	on, _ = sel.X.(*ast.Ident)
	return on, as.Rhs[0]
}

// enclosing is the function declaration a node stands in.
func enclosing(stack []ast.Node) *ast.FuncDecl {
	for _, n := range stack {
		if fn, ok := n.(*ast.FuncDecl); ok {
			return fn
		}
	}
	return nil
}

func isFunc(e ast.Expr) bool {
	_, ok := e.(*ast.FuncLit)
	return ok
}

func isNil(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "nil"
}
