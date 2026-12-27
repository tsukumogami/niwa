package cli

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// applyPipelineSinks are the workspace entry points into the apply
// pipeline. Every Applier comes from NewApplier, so a command that calls
// applier.Create or Apply reaches NewApplier first.
var applyPipelineSinks = map[string]bool{"NewApplier": true, "ReconcileAndReloadConfig": true}

const workspacePkgPath = "github.com/tsukumogami/niwa/internal/workspace"

// pipelineGraph is a call and reference graph of one package, built from
// type information. A node is a package-level function, variable or method,
// or a field of a struct type the package declares. A node's edges are
// every such object its body, initializer or any value assigned to it
// refers to, calls or not, so passing a function as a value counts. A call
// through an interface method reaches every method of that name in the
// package whose type implements the interface. Counting every reference as
// a call can only say a command reaches the pipeline when it doesn't, never
// the other way round. Inside the workspace package the same graph finds
// the functions that reach a sink (workspaceReachers), and the cli walk
// counts a use of one as a use of the sink. Calls into any other package
// aren't followed; TestApplyPipelineSinksCalledOnlyFromCLI keeps the sinks
// and the reachers out of every other package.
type pipelineGraph struct {
	info     *types.Info
	pkg      *types.Package
	bodies   map[types.Object][]ast.Node
	methods  map[string][]*types.Func // the package's concrete methods by name
	yes      map[types.Object]string  // a node that reaches a sink -> the next name on its path
	reachers map[string]bool          // workspace functions that reach a sink, by full name
}

const (
	cliPkgPath       = "github.com/tsukumogami/niwa/internal/cli"
	provisionPkgPath = "github.com/tsukumogami/niwa/internal/provision"
)

// newPipelineGraph type-checks files as the package at pkgPath. reachers
// names the workspace functions and methods, by types.Func.FullName, that
// reach a sink inside the workspace package; a use of one counts as a use of
// the sink.
func newPipelineGraph(t *testing.T, fset *token.FileSet, files []*ast.File, pkgPath string, reachers map[string]bool) *pipelineGraph {
	t.Helper()
	info := &types.Info{
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	pkg, err := checkPipelinePackage(fset, pkgPath, files, info)
	if err != nil {
		t.Fatalf("type-checking %s: %v", pkgPath, err)
	}
	g := &pipelineGraph{info: info, pkg: pkg, bodies: map[types.Object][]ast.Node{}, methods: map[string][]*types.Func{}, yes: map[types.Object]string{}, reachers: reachers}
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
	// in an init, say) is part of what calling the variable runs. A struct
	// field of a type declared in the package is a node too: every value
	// assigned to it (x.f = v) or given for it in a literal (T{f: v}) is part
	// of what calling the field runs, whichever value of the type holds it.
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) != len(n.Rhs) {
					return true
				}
				for i, lhs := range n.Lhs {
					var v *types.Var
					switch l := lhs.(type) {
					case *ast.Ident:
						if u, ok := info.Uses[l].(*types.Var); ok && u.Parent() == pkg.Scope() {
							v = u
						}
					case *ast.SelectorExpr:
						if u, ok := info.Uses[l.Sel].(*types.Var); ok && u.IsField() && u.Pkg() == pkg {
							v = u
						}
					}
					if v != nil && !isCommandLit(n.Rhs[i]) {
						g.bodies[v] = append(g.bodies[v], n.Rhs[i])
					}
				}
			case *ast.KeyValueExpr:
				if k, ok := n.Key.(*ast.Ident); ok {
					if v, ok := info.Uses[k].(*types.Var); ok && v.IsField() && v.Pkg() == pkg {
						g.bodies[v] = append(g.bodies[v], n.Value)
					}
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
// function, method, package-level variable or struct field of the package,
// and for an interface method every method of that name in the package whose
// type implements the interface.
func (g *pipelineGraph) targets(obj types.Object) []types.Object {
	switch o := obj.(type) {
	case *types.Var:
		if o.Pkg() == g.pkg && (o.Parent() == g.pkg.Scope() || o.IsField()) {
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

// isSink reports whether obj is a pipeline entry point, or a function or
// method of the workspace or provision package that reaches one there.
func (g *pipelineGraph) isSink(obj types.Object) bool {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil {
		return false
	}
	isFunc := fn.Type().(*types.Signature).Recv() == nil
	return isFunc && fn.Pkg().Path() == workspacePkgPath && applyPipelineSinks[fn.Name()] || g.reachers[fn.FullName()]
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
		if g.isSink(obj) {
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

// parseGoFiles parses the non-test Go files directly in dir that a build
// for this platform compiles, or none when dir holds no package.
func parseGoFiles(t *testing.T, fset *token.FileSet, dir string) []*ast.File {
	t.Helper()
	bp, err := build.ImportDir(dir, 0)
	if err != nil {
		if _, none := err.(*build.NoGoError); none {
			return nil
		}
		t.Fatal(err)
	}
	var files []*ast.File
	for _, base := range bp.GoFiles {
		name := filepath.Join(dir, base)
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
	fset := pipelineFileSet()
	reachers := pipelineReachers(t, fset)
	files := parseGoFiles(t, fset, ".")
	g := newPipelineGraph(t, fset, files, cliPkgPath, reachers)

	reaching, missing := pipelineCommands(fset, files, g)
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

// pipelineCommands returns every cobra command literal in files whose run
// can reach a sink, as "<use> (<file>:<line>)", and those of them that lack
// the pipeline annotation, with the path to the sink.
func pipelineCommands(fset *token.FileSet, files []*ast.File, g *pipelineGraph) (reaching, missing []string) {
	later := commandAssignments(files, g.info)
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok || !isCommandLit(cl) {
				return true
			}
			fields := later[cl]
			for _, elt := range cl.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if k, ok := kv.Key.(*ast.Ident); ok {
					fields = append(fields, commandField{k.Name, kv.Value})
				}
			}
			runs, annotated, via := false, false, ""
			for _, fl := range fields {
				switch {
				case fl.name == "Annotations":
					ast.Inspect(fl.value, func(x ast.Node) bool {
						if id, ok := x.(*ast.Ident); ok && id.Name == "applyPipelineAnnotation" {
							annotated = true
						}
						return true
					})
				case strings.HasSuffix(fl.name, "Run") || strings.HasSuffix(fl.name, "RunE"):
					if ok, first := g.reachesNode(fl.value); ok && !runs {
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
	return reaching, missing
}

// commandField is one field a command literal sets, in the literal or later.
type commandField struct {
	name  string
	value ast.Node
}

// commandLit returns the cobra.Command literal e is, or is the address of.
func commandLit(e ast.Expr) *ast.CompositeLit {
	if !isCommandLit(e) {
		return nil
	}
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	return e.(*ast.CompositeLit)
}

// commandAssignments finds the fields set on a command after its literal:
// cmd.RunE = ..., cmd.Annotations = ... and cmd.Annotations[k] = ..., where
// cmd is a package variable or a local holding the literal. An index
// assignment is recorded as an Annotations field holding the key.
func commandAssignments(files []*ast.File, info *types.Info) map[*ast.CompositeLit][]commandField {
	holds := map[types.Object]*ast.CompositeLit{}
	hold := func(id *ast.Ident, e ast.Expr) {
		cl := commandLit(e)
		if cl == nil {
			return
		}
		if obj := info.Defs[id]; obj != nil {
			holds[obj] = cl
		} else if obj := info.Uses[id]; obj != nil {
			holds[obj] = cl
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, id := range n.Names {
					if i < len(n.Values) {
						hold(id, n.Values[i])
					}
				}
			case *ast.AssignStmt:
				if len(n.Lhs) == len(n.Rhs) {
					for i, lhs := range n.Lhs {
						if id, ok := lhs.(*ast.Ident); ok {
							hold(id, n.Rhs[i])
						}
					}
				}
			}
			return true
		})
	}
	// cmd.F, returning the literal cmd holds.
	field := func(e ast.Expr) (*ast.CompositeLit, string) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return nil, ""
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return nil, ""
		}
		return holds[info.Uses[x]], sel.Sel.Name
	}
	out := map[*ast.CompositeLit][]commandField{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != len(as.Rhs) {
				return true
			}
			for i, lhs := range as.Lhs {
				if ix, ok := lhs.(*ast.IndexExpr); ok {
					if cl, name := field(ix.X); cl != nil && name == "Annotations" {
						out[cl] = append(out[cl], commandField{name, ix.Index})
					}
					continue
				}
				if cl, name := field(lhs); cl != nil {
					out[cl] = append(out[cl], commandField{name, as.Rhs[i]})
				}
			}
			return true
		})
	}
	return out
}

// workspaceReachers returns the functions and methods of the workspace
// package, parsed in files, that reach a sink, by types.Func.FullName; the
// sinks are among them.
func workspaceReachers(t *testing.T, fset *token.FileSet, files []*ast.File) map[string]bool {
	t.Helper()
	return packageReachers(t, fset, files, workspacePkgPath, nil)
}

// pipelineReachers adds to the workspace package's reachers those of
// internal/provision, which the commands with no person attached provision
// through.
func pipelineReachers(t *testing.T, fset *token.FileSet) map[string]bool {
	t.Helper()
	out := workspaceReachers(t, fset, parseGoFiles(t, fset, filepath.Join("..", "workspace")))
	through := packageReachers(t, fset, parseGoFiles(t, fset, filepath.Join("..", "provision")), provisionPkgPath, out)
	if !through[provisionPkgPath+".Instance"] {
		t.Error("provision.Instance doesn't reach the apply pipeline, so the walk reads the wrong function")
	}
	for name := range through {
		out[name] = true
	}
	return out
}

// packageReachers is workspaceReachers for the package at pkgPath, where a
// use of one of known counts as a use of a sink.
func packageReachers(t *testing.T, fset *token.FileSet, files []*ast.File, pkgPath string, known map[string]bool) map[string]bool {
	t.Helper()
	g := newPipelineGraph(t, fset, files, pkgPath, known)
	out := map[string]bool{}
	for obj := range g.bodies {
		fn, ok := obj.(*types.Func)
		if !ok {
			continue
		}
		if g.isSink(fn) || g.reaches(fn, map[types.Object]bool{}) {
			out[fn.FullName()] = true
		}
	}
	return out
}

// The walk above follows calls inside the cli package and, through the
// reachers, inside the workspace and provision packages. No other package uses
// the pipeline entry points or a workspace function that reaches them, so
// no command reaches them through another package; this fails when one
// starts to. Each package is type-checked, so an aliased or dot import is
// seen as the workspace package it is.
func TestApplyPipelineSinksCalledOnlyFromCLI(t *testing.T) {
	fset := pipelineFileSet()
	reachers := pipelineReachers(t, fset)
	moduleRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, root := range []string{"..", filepath.Join("..", "..", "cmd")} {
		err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if dir == "." || dir == filepath.Join("..", "cli") || dir == filepath.Join("..", "workspace") || dir == filepath.Join("..", "provision") {
				return nil
			}
			files := parseGoFiles(t, fset, dir)
			if len(files) == 0 {
				return nil
			}
			abs, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(moduleRoot, abs)
			if err != nil {
				return err
			}
			pkgPath := "github.com/tsukumogami/niwa/" + filepath.ToSlash(rel)
			checked++
			for _, use := range sinkUses(t, fset, pkgPath, files, reachers) {
				t.Errorf("%s uses %s; the annotation walk only follows calls inside internal/cli, internal/provision and internal/workspace", pkgPath, use)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// The tree holds dozens of packages; a walk that finds a handful has
	// stopped looking.
	if checked < 40 {
		t.Errorf("type-checked %d packages, want every package under internal/ and cmd/", checked)
	}
}

// pipelineTypes is the file set and source importer every apply-pipeline
// test type-checks with, so the packages they import, the standard library
// and cobra among them, are type-checked from source once per test binary
// rather than once per test. A test's own package is checked by Check from
// its own parsed files, never taken from the importer, so no test sees
// another's package. go/types importers aren't safe for concurrent use, so
// every check holds mu.
var pipelineTypes struct {
	once sync.Once
	mu   sync.Mutex
	fset *token.FileSet
	imp  types.Importer
}

// pipelineFileSet is the file set the apply-pipeline tests parse into. A
// test that type-checks parses into it, not a token.NewFileSet of its own,
// and checks through checkPipelinePackage.
func pipelineFileSet() *token.FileSet {
	pipelineTypes.once.Do(func() {
		pipelineTypes.fset = token.NewFileSet()
		pipelineTypes.imp = importer.ForCompiler(pipelineTypes.fset, "source", nil)
	})
	return pipelineTypes.fset
}

// checkPipelinePackage type-checks files, parsed into pipelineFileSet, as
// the package at pkgPath.
func checkPipelinePackage(fset *token.FileSet, pkgPath string, files []*ast.File, info *types.Info) (*types.Package, error) {
	if fset != pipelineFileSet() {
		return nil, fmt.Errorf("type-checking %s: its files weren't parsed into pipelineFileSet", pkgPath)
	}
	pipelineTypes.mu.Lock()
	defer pipelineTypes.mu.Unlock()
	conf := types.Config{Importer: pipelineTypes.imp}
	return conf.Check(pkgPath, fset, files, info)
}

// sinkUses type-checks files as the package at pkgPath and returns every
// use of a pipeline sink or of a workspace reacher in them, by name, sorted.
func sinkUses(t *testing.T, fset *token.FileSet, pkgPath string, files []*ast.File, reachers map[string]bool) []string {
	t.Helper()
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
	if _, err := checkPipelinePackage(fset, pkgPath, files, info); err != nil {
		t.Fatalf("type-checking %s: %v", pkgPath, err)
	}
	g := &pipelineGraph{reachers: reachers}
	var out []string
	for _, obj := range info.Uses {
		if g.isSink(obj) {
			out = append(out, "workspace."+obj.Name())
		}
	}
	sort.Strings(out)
	return out
}

// unannotatedBuiltins returns the names on the built-in pipeline list that
// no annotated command is called.
func unannotatedBuiltins(builtins, annotated []string) []string {
	have := map[string]bool{}
	for _, n := range annotated {
		have[n] = true
	}
	var out []string
	for _, n := range builtins {
		if !have[n] {
			out = append(out, n)
		}
	}
	return out
}

// Every name on config's built-in pipeline list is an annotated command, so
// the list can't name a command that no longer reaches the pipeline, or one
// renamed away from its annotation.
func TestBuiltinPipelineListNamesAnnotatedCommands(t *testing.T) {
	if got := unannotatedBuiltins([]string{"apply", "gone"}, []string{"apply", "a"}); strings.Join(got, ",") != "gone" {
		t.Errorf("unannotatedBuiltins = %q, want [gone]", got)
	}
	for _, name := range unannotatedBuiltins(config.DefaultApplyPipelineCommands(), applyPipelineCommandNames()) {
		t.Errorf("config's built-in pipeline list names %q, which no command carrying %s is called", name, applyPipelineAnnotation)
	}
}
