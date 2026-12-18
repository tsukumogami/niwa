package cli

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// applyPipelineSinks are the workspace entry points into the apply
// pipeline. Every Applier comes from NewApplier, so a command that calls
// applier.Create or Apply reaches NewApplier first.
var applyPipelineSinks = map[string]bool{"NewApplier": true, "ReconcileAndReloadConfig": true}

const workspacePkgPath = "github.com/tsukumogami/niwa/internal/workspace"

// pipelineGraph is a call and reference graph of the cli package, built
// from type information. A node is a cli package-level function, variable
// or method. A node's edges are every such object its body, initializer or
// any value assigned to it refers to, calls or not, so passing a function
// as a value counts. A call through an interface method reaches every cli
// method of that name whose type implements the interface. Counting every
// reference as a call can only say a command reaches the pipeline when it
// doesn't, never the other way round. A call into another package isn't
// followed; TestApplyPipelineSinksCalledOnlyFromCLI keeps the sinks out of
// every other package.
type pipelineGraph struct {
	info    *types.Info
	pkg     *types.Package
	bodies  map[types.Object][]ast.Node
	methods map[string][]*types.Func // cli concrete methods by name
	yes     map[types.Object]string  // a node that reaches a sink -> the next name on its path
}

func newPipelineGraph(t *testing.T, fset *token.FileSet, files []*ast.File) *pipelineGraph {
	t.Helper()
	info := &types.Info{
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check("github.com/tsukumogami/niwa/internal/cli", fset, files, info)
	if err != nil {
		t.Fatalf("type-checking the cli package: %v", err)
	}
	g := &pipelineGraph{info: info, pkg: pkg, bodies: map[types.Object][]ast.Node{}, methods: map[string][]*types.Func{}, yes: map[types.Object]string{}}
	for _, f := range files {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				obj := info.Defs[d.Name]
				if d.Body == nil || obj == nil {
					continue
				}
				g.bodies[obj] = append(g.bodies[obj], d.Body)
				if fn, ok := obj.(*types.Func); ok && fn.Type().(*types.Signature).Recv() != nil {
					g.methods[fn.Name()] = append(g.methods[fn.Name()], fn)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, name := range vs.Names {
						obj := info.Defs[name]
						if obj == nil {
							continue
						}
						if i < len(vs.Values) && !isCommandLit(vs.Values[i]) {
							g.bodies[obj] = append(g.bodies[obj], vs.Values[i])
						}
					}
				}
			}
		}
	}
	// A value assigned to a package-level variable anywhere (a hook swapped
	// in an init, say) is part of what calling the variable runs.
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != len(as.Rhs) {
				return true
			}
			for i, lhs := range as.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				if v, ok := info.Uses[id].(*types.Var); ok && v.Parent() == pkg.Scope() && !isCommandLit(as.Rhs[i]) {
					g.bodies[v] = append(g.bodies[v], as.Rhs[i])
				}
			}
			return true
		})
	}
	return g
}

// isCommandLit reports whether e is a cobra.Command literal or its address.
// A command variable is never called, so its literal isn't part of what a
// reference to the variable runs; each literal is judged on its own.
func isCommandLit(e ast.Expr) bool {
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}
	sel, ok := cl.Type.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Command"
}

// targets returns the nodes a use of obj can run: obj itself when it is a
// cli function, method or package-level variable, and for an interface
// method every cli method of that name whose type implements the interface.
func (g *pipelineGraph) targets(obj types.Object) []types.Object {
	switch o := obj.(type) {
	case *types.Var:
		if o.Pkg() == g.pkg && o.Parent() == g.pkg.Scope() {
			return []types.Object{o}
		}
	case *types.Func:
		sig := o.Type().(*types.Signature)
		if sig.Recv() != nil {
			if iface, ok := sig.Recv().Type().Underlying().(*types.Interface); ok {
				var out []types.Object
				for _, m := range g.methods[o.Name()] {
					recv := m.Type().(*types.Signature).Recv().Type()
					if _, ptr := recv.(*types.Pointer); !ptr {
						recv = types.NewPointer(recv)
					}
					// *T's method set holds T's methods too.
					if types.Implements(recv, iface) {
						out = append(out, m)
					}
				}
				return out
			}
		}
		if o.Pkg() == g.pkg {
			return []types.Object{o}
		}
	}
	return nil
}

func isSink(obj types.Object) bool {
	fn, ok := obj.(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == workspacePkgPath && applyPipelineSinks[fn.Name()]
}

// reachesNode reports whether n refers to a pipeline sink directly or
// through any node it names, and the first name on that path. Each
// question walks with its own visited set, and only a yes is remembered, so
// a cycle can't hide a path.
func (g *pipelineGraph) reachesNode(n ast.Node) (bool, string) {
	return g.reachesFrom(n, map[types.Object]bool{})
}

func (g *pipelineGraph) reachesFrom(n ast.Node, visited map[types.Object]bool) (bool, string) {
	via := ""
	ast.Inspect(n, func(x ast.Node) bool {
		if via != "" {
			return false
		}
		id, ok := x.(*ast.Ident)
		if !ok {
			return true
		}
		obj := g.info.Uses[id]
		if obj == nil {
			return false
		}
		if isSink(obj) {
			via = "workspace." + obj.Name()
			return false
		}
		for _, target := range g.targets(obj) {
			if g.reaches(target, visited) {
				via = label(target)
				return false
			}
		}
		return false
	})
	return via != "", via
}

func (g *pipelineGraph) reaches(obj types.Object, visited map[types.Object]bool) bool {
	if g.yes[obj] != "" {
		return true
	}
	if visited[obj] {
		return false
	}
	visited[obj] = true
	for _, b := range g.bodies[obj] {
		if ok, via := g.reachesFrom(b, visited); ok {
			g.yes[obj] = via
			return true
		}
	}
	return false
}

// label names a node for a failure message.
func label(obj types.Object) string {
	if fn, ok := obj.(*types.Func); ok {
		if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
			return types.TypeString(recv.Type(), func(*types.Package) string { return "" }) + "." + fn.Name()
		}
	}
	return obj.Name()
}

// path names the chain from a command's run to the sink.
func (g *pipelineGraph) path(first string) string {
	out := []string{first}
	byLabel := map[string]types.Object{}
	for obj := range g.yes {
		byLabel[label(obj)] = obj
	}
	name := first
	for i := 0; i < 50; i++ {
		obj, ok := byLabel[name]
		if !ok {
			break
		}
		name = g.yes[obj]
		out = append(out, name)
	}
	return strings.Join(out, " -> ")
}

// parseGoFiles parses the non-test Go files directly in dir.
func parseGoFiles(t *testing.T, fset *token.FileSet, dir string) []*ast.File {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return files
}

// commandUse returns the first word of a cobra.Command literal's Use.
func commandUse(cl *ast.CompositeLit) string {
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Use" {
			if lit, ok := kv.Value.(*ast.BasicLit); ok {
				s, _ := strconv.Unquote(lit.Value)
				if f := strings.Fields(s); len(f) > 0 {
					return f[0]
				}
			}
		}
	}
	return "?"
}

// Every cobra command literal in the cli package whose run can reach
// workspace.NewApplier or workspace.ReconcileAndReloadConfig carries the
// apply-pipeline annotation. The commands are found by what they call, not
// by name, so a new command that reaches the pipeline without the
// annotation fails here, naming the path.
func TestApplyPipelineReachersAreAnnotated(t *testing.T) {
	fset := token.NewFileSet()
	files := parseGoFiles(t, fset, ".")
	g := newPipelineGraph(t, fset, files)

	var reaching, missing []string
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok || !isCommandLit(cl) {
				return true
			}
			runs, annotated, via := false, false, ""
			for _, elt := range cl.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				switch {
				case k.Name == "Annotations":
					ast.Inspect(kv.Value, func(x ast.Node) bool {
						if id, ok := x.(*ast.Ident); ok && id.Name == "applyPipelineAnnotation" {
							annotated = true
						}
						return true
					})
				case strings.HasSuffix(k.Name, "Run") || strings.HasSuffix(k.Name, "RunE"):
					if ok, first := g.reachesNode(kv.Value); ok && !runs {
						runs, via = true, first
					}
				}
			}
			if runs {
				where := fset.Position(cl.Pos())
				name := commandUse(cl) + " (" + filepath.Base(where.Filename) + ":" + strconv.Itoa(where.Line) + ")"
				reaching = append(reaching, name)
				if !annotated {
					missing = append(missing, name+" via "+g.path(via))
				}
			}
			return true
		})
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("command %s reaches the apply pipeline but lacks the %s annotation", m, applyPipelineAnnotation)
	}
	for _, want := range []string{"apply", "create", "init", "reset", "dispatch", "watch", "from-hook", "resume", "make", "retry"} {
		found := false
		for _, r := range reaching {
			if strings.HasPrefix(r, want+" ") {
				found = true
			}
		}
		if !found {
			t.Errorf("the walk did not find %s reaching the apply pipeline; reaching = %q", want, reaching)
		}
	}
}

// The walk above follows calls inside the cli package only. No other
// package calls the pipeline entry points, so no command reaches them
// through another package; this fails when one starts to.
func TestApplyPipelineSinksCalledOnlyFromCLI(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		if dir == "." || dir == filepath.Join("..", "cli") || dir == filepath.Join("..", "workspace") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || !applyPipelineSinks[sel.Sel.Name] {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "workspace" {
				t.Errorf("%s calls workspace.%s; the annotation walk only follows calls inside internal/cli", path, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
