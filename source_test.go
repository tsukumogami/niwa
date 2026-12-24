package niwa_test

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
)

// library is the packages the library is made of, the exported one and every
// package of this module it reaches on any platform or build tag. Each is a
// directory of this module.
func library(t *testing.T) []string {
	t.Helper()
	dirs := []string{"."}
	for i := 0; i < len(dirs); i++ {
		for _, f := range parseDir(t, dirs[i], false) {
			for _, spec := range f.Imports {
				p, err := strconv.Unquote(spec.Path.Value)
				must(t, err)
				if dir, ours := strings.CutPrefix(p, module+"/"); ours && !slices.Contains(dirs, dir) {
					dirs = append(dirs, dir)
				}
			}
		}
	}
	return dirs
}

// neverSkip is the packages whose tests report a check that can't run
// through checkrun and never skip.
var neverSkip = []string{
	".", "compat/check", "internal/apisurface", "internal/authcheck", "internal/checkrun", "internal/enginebase", "internal/filelock", "internal/formatcheck", "internal/formatdef",
	"internal/instancelock", "internal/modserve", "internal/removalpass", "internal/sessionlist", "internal/testutil/fixturews",
}

// parsed keeps what parseDir returned.
var parsed = map[string]map[string]*ast.File{}

// parseDir parses dir's Go files, the tests or the rest.
func parseDir(t *testing.T, dir string, tests bool) map[string]*ast.File {
	t.Helper()
	key := fmt.Sprint(dir, " ", tests)
	if files, done := parsed[key]; done {
		return files
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	must(t, err)
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") != tests {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
		must(t, err)
		files[p] = f
	}
	parsed[key] = files
	return files
}

// processWide lists what in f belongs to the process a caller runs, and not
// to a library in it, each with the declaration that holds it.
func processWide(f *ast.File) []string {
	var found []string
	for _, d := range f.Decls {
		in := "var"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = fn.Name.Name
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				pkg, ok := n.X.(*ast.Ident)
				if !ok {
					break
				}
				if pkg.Name == "os" && slices.Contains([]string{"Stdin", "Stdout", "Stderr", "Exit", "Executable"}, n.Sel.Name) {
					found = append(found, in+": os."+n.Sel.Name)
				}
				// Its default logger prints to standard error.
				if pkg.Name == "log" {
					found = append(found, in+": log."+n.Sel.Name)
				}
			case *ast.ImportSpec:
				if p := n.Path.Value; n.Name != nil && (p == `"os"` || p == `"log"`) {
					found = append(found, "import: "+strings.Trim(p, `"`)+" under another name")
				}
			case *ast.BasicLit:
				if s, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && strings.Contains(s, "NIWA_BIN") {
					found = append(found, in+": NIWA_BIN")
				}
			}
			return true
		})
	}
	return found
}

// notRunByTheLibrary lists the places processWide finds in a package of the
// library, each with the reason it is let be. A second use of one name in one
// declaration is a place of its own, with (2) after it.
var notRunByTheLibrary = func() map[string]string {
	const (
		apply    = "niwa apply and niwa create, which the library doesn't call"
		worktree = "niwa's worktree commands, which the library doesn't call"
		hooks    = "niwa apply and the worktree hooks, which the library doesn't call"
		fallback = "the writer when a caller gives none, in code only apply and the worktree commands run"
	)
	return map[string]string{
		"internal/config/swaprecover.go var: os.Stderr": "written to by config.Discover and the refresh when they put a configuration back; the library looks with config.DiscoverReadOnly",
		// The library does call what may print here.
		"internal/vault/infisical/bounds.go var: os.Stderr": "written to only after AllowTestTimeout, which only niwa's main calls",

		"internal/watch/containment.go var: os.Executable":                                  "names niwa to a review session's guard hook, which niwa watch installs",
		"internal/workspace/apply.go NewApplier: os.Stderr":                                 apply,
		"internal/workspace/apply.go renderUnwiredNotices: os.Stderr":                       apply,
		"internal/workspace/harness_compat.go WorktreeDelegationFor: os.Executable":         apply,
		"internal/workspace/materialize.go emitReports: os.Stderr":                          fallback,
		"internal/workspace/materialize.go stderr: os.Stderr":                               fallback,
		"internal/workspace/materialize.go stderr: os.Stderr (2)":                           fallback,
		"internal/workspace/materialize.go warnPromoteUnsupplied: os.Stderr":                fallback,
		"internal/workspace/materialize.go var: NIWA_BIN":                                   "the name apply writes niwa's path under in a settings document; it isn't read",
		"internal/workspace/root_materializer.go MaterializeWorkspaceRoot: os.Executable":   apply,
		"internal/workspace/session_context.go rootContextNiwaPath: os.Executable":          apply,
		"internal/workspace/worktree_content.go reporterFor: os.Stderr":                     fallback,
		"internal/workspace/worktree_content.go reportWorktreeWarnings: os.Stderr":          fallback,
		"internal/workspace/worktree_content.go runWorktreeHooks: os.Stderr":                worktree,
		"internal/worktree/attach_state.go ReadAttachState: log.Printf":                     worktree,
		"internal/worktree/session_discovery.go DiscoverClaudeSessionID: os.Stderr":         worktree,
		"internal/worktree/session_lifecycle.go ListSessionLifecycleStates: log.Printf":     hooks,
		"internal/worktree/session_lifecycle.go ListSessionLifecycleStates: log.Printf (2)": hooks,
	}
}()

// The library never prints for its caller, ends its caller's process or
// looks for a niwa binary.
func TestTheLibraryLeavesTheProcessAlone(t *testing.T) {
	seen := map[string]bool{}
	for _, dir := range library(t) {
		files := parseDir(t, dir, false)
		if len(files) == 0 {
			t.Errorf("%s holds no Go file", dir)
		}
		for path, f := range files {
			times := map[string]int{}
			for _, name := range processWide(f) {
				if times[name]++; times[name] > 1 {
					name += fmt.Sprintf(" (%d)", times[name])
				}
				seen[filepath.ToSlash(path)+" "+name] = true
			}
		}
	}
	for place := range seen {
		if why, listed := notRunByTheLibrary[place]; !listed || why == "" {
			t.Errorf("%s, and notRunByTheLibrary doesn't say why it may", place)
		}
	}
	for place := range notRunByTheLibrary {
		if !seen[place] {
			t.Errorf("notRunByTheLibrary lists %s, which is gone", place)
		}
	}
	const planted = "package p\n\nimport (\n\t\"log\"\n\tother \"os\"\n)\n\nfunc f() {\n\tprint(os.Stdin, os.Stdout, os.Stderr, os.Getenv(\"NIWA_BIN\"))\n\tos.Executable()\n\tos.Exit(1)\n\tlog.Print()\n}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, 0)
	must(t, err)
	if got := processWide(f); len(got) != 8 {
		t.Errorf("in a file that names all eight, the test finds %v", got)
	}
}

// Each part that several of niwa's commands and the library share is defined
// once, in the package that owns it, and nowhere in the command package.
func TestSharedPartsHaveOneOwner(t *testing.T) {
	// The second name is the one it had in the command package, where a second
	// definition would come back.
	for owner, parts := range map[string][][2]string{
		"internal/enginebase": {
			{"HomeDir", "userHomeDir"},
			{"LoadRegistry", "loadRegistry"},
			{"GroupRegistryRoots", "groupRegistryRoots"},
			{"DispatchLaunchSpec", "dispatchLaunchSpec"},
		},
		"internal/sessionlist": {{"State", "sessionState"}},
		"internal/authcheck": {
			{"Check", "checkSessionIn"},
			{"Bind", "bindFound"},
			{"NewBindReader", "newCLIBindReader"},
			{"addRoleFacts", "addRoleFacts"},
			{"addPassOn", "addPassOn"},
			{"addGateOperations", "addGateOperations"},
			{"rootSessionFact", "rootSessionFact"},
			{"checkDispatchMarker", "checkDispatchMarker"},
			{"checkParent", "checkParent"},
			{"resumedDispatch", "resumedDispatch"},
			{"DispatchersOf", "dispatchersOf"},
			{".DispatchersCap", ".dispatchersCap"},
			{".ChildShare", ".childShare"},
			{".Passable", ".passable"},
			{"LaunchPermission", "launchPermission"},
			{"RecordLaunchPermission", "recordLaunchPermission"},
			{"TakesPermissionMode", "takesPermissionMode"},
			{"TakesClaudeModes", "takesClaudeModes"},
			{"MachineIdentity", "machineIdentity"},
			{"MachineRoleReads", "machineRoleReads"},
			{"LoadPolicy"},
			{"LoadPolicyLayers", "loadPolicyLayers"},
			{"ReadLineage", "readLineage"},
			{"ScanLineageFor", "scanLineageFor"},
			{"MatchRecordByCwd", "matchRecordByCwd"},
			{"SessionNameRe", "dispatchSessionNameRe"},
			{".Held"},
		},
		"internal/instancelock": {{"TryFunc", "tryInstanceLockFunc"}, {"Try", "tryInstanceLock"}},
		"internal/removalpass": {
			{"PreflightKept", "preflightKept"},
			{"RunDestroyScan", "runDestroyScan"},
			{"NewDestroyWorktrees", "newDestroyWorktrees"},
			{".askQuestion", ".askQuestion"},
			{"EvaluateFunc", "evaluateFunc"},
			{"Verdicts", "verdicts"},
			{"ListProcessesFunc", "listProcessesFunc"},
			{"InstanceSessions", "instanceSessions"},
			{"UnplacedMapping", "unplacedMapping"},
			{"UnreadMayName", "unreadMayName"},
			{"RepairRecordStep", "repairRecordStep"},
			{"UnownedWhy", "unownedWhy"},
		},
	} {
		for _, names := range parts {
			if got := count(t, owner, names[0]); got != 1 {
				t.Errorf("%s defines %s %d times, want once", owner, names[0], got)
			}
			for _, name := range names {
				if got := count(t, "internal/cli", name); got != 0 {
					t.Errorf("internal/cli defines %s, which %s owns", name, owner)
				}
			}
		}
	}
	if count(t, "internal/cli", "recordStoreRoot") != 0 {
		t.Error("internal/cli defines recordStoreRoot, which internal/sessionlist owns")
	}
}

// count is how many times dir's files, tests left out, define name at
// package level. A method's name starts with a dot.
func count(t *testing.T, dir, name string) int {
	t.Helper()
	n := 0
	for _, f := range parseDir(t, dir, false) {
		for _, d := range defined(f) {
			if d == name {
				n++
			}
		}
	}
	return n
}

// defined is the functions, methods and variables f defines at package level.
func defined(f *ast.File) []string {
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name.Name)
			} else {
				names = append(names, "."+d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok {
					for _, id := range v.Names {
						names = append(names, id.Name)
					}
				}
			}
		}
	}
	return names
}

// surfaceBreaks lists what f exports that would keep a later release from
// adding a field freely: an alias, an interface, a variable that isn't an
// error value, and a field or signature that names an internal package's type.
func surfaceBreaks(f *ast.File) []string {
	internal := map[string]bool{}
	for _, i := range f.Imports {
		p, err := strconv.Unquote(i.Path.Value)
		if err != nil || !strings.Contains(p, "/internal/") {
			continue
		}
		name := path.Base(p)
		if i.Name != nil {
			name = i.Name.Name
		}
		internal[name] = true
	}
	var found []string
	check := func(of string, n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && internal[x.Name] {
					found = append(found, of+" names "+x.Name+"."+sel.Sel.Name)
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.IsExported() {
				check(d.Name.Name, d.Type)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					if s.Assign.IsValid() {
						found = append(found, s.Name.Name+" is an alias")
					}
					switch typ := s.Type.(type) {
					case *ast.InterfaceType:
						found = append(found, s.Name.Name+" is an interface")
					case *ast.StructType:
						for _, field := range typ.Fields.List {
							if len(field.Names) == 0 || slices.ContainsFunc(field.Names, (*ast.Ident).IsExported) {
								check(s.Name.Name, field.Type)
							}
						}
					default:
						check(s.Name.Name, typ)
					}
				case *ast.ValueSpec:
					for _, id := range s.Names {
						if d.Tok == token.VAR && id.IsExported() && !isError(s) {
							found = append(found, id.Name+" is a variable")
						}
					}
				}
			}
		}
	}
	return found
}

// isError reports whether v's variables are of type error: declared so, or
// each set to what errors.New returns.
func isError(v *ast.ValueSpec) bool {
	if v.Type != nil {
		typ, ok := v.Type.(*ast.Ident)
		return ok && typ.Name == "error"
	}
	for _, value := range v.Values {
		call, ok := value.(*ast.CallExpr)
		if !ok {
			return false
		}
		if fn, ok := call.Fun.(*ast.SelectorExpr); !ok || fmt.Sprint(fn.X, ".", fn.Sel) != "errors.New" {
			return false
		}
	}
	return true
}

// Every exported struct is this package's own, and a caller reads it or names
// the fields it sets, so a later release can add a field to one.
func TestTheExportedSurfaceCanGrow(t *testing.T) {
	for path, f := range parseDir(t, ".", false) {
		for _, b := range surfaceBreaks(f) {
			t.Errorf("%s: %s", path, b)
		}
	}
	const planted = "package p\n\nimport \"example.com/m/internal/x\"\n\ntype A = x.T\n\ntype I interface{}\n\ntype S struct {\n\tF x.T\n\tkept x.T\n}\n\nvar V int\n\nvar ErrV error\n\nvar ErrNew = errors.New(\"\")\n\nvar ErrInt = 1\n\nvar ErrMade = made()\n\nfunc F(x.T) {}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	want := []string{"A is an alias", "A names x.T", "I is an interface", "S names x.T", "V is a variable", "ErrInt is a variable", "ErrMade is a variable", "F names x.T"}
	if got := surfaceBreaks(f); !slices.Equal(got, want) {
		t.Errorf("in a file with one of each, the test finds %q, want %q", got, want)
	}
}

// A test of these packages that can't make its check says so through
// checkrun, so it can't go unmade in CI undeclared.
func TestNoTestSkipsItself(t *testing.T) {
	for _, dir := range neverSkip {
		for path, f := range parseDir(t, dir, true) {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && slices.Contains([]string{"Skip", "Skipf", "SkipNow"}, sel.Sel.Name) {
					t.Errorf("%s calls %s", path, sel.Sel.Name)
				}
				return true
			})
		}
	}
}

// uses is what a program outside this module does with the library.
type uses struct {
	calls  []string // the library's functions it calls
	breaks []string // what a release that keeps the promise could break
}

// usesOf reads the files of a program outside this module.
func usesOf(files map[string]*ast.File) uses {
	var found uses
	ours := func(e ast.Expr) (string, bool) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		x, ok := sel.X.(*ast.Ident)
		return sel.Sel.Name, ok && x.Name == path.Base(module)
	}
	for _, f := range files {
		for _, i := range f.Imports {
			p, err := strconv.Unquote(i.Path.Value)
			if err != nil || strings.Contains(p, "/internal/") {
				found.breaks = append(found.breaks, "imports "+i.Path.Value)
			}
			if p == module && i.Name != nil {
				found.breaks = append(found.breaks, "imports the library as "+i.Name.Name)
			}
		}
		// literal looks at one literal of the type typ. A list's or a map's
		// type is also that of the literals in it that name none.
		var literal func(l *ast.CompositeLit, typ ast.Expr)
		literal = func(l *ast.CompositeLit, typ ast.Expr) {
			var in ast.Expr
			switch t := typ.(type) {
			case *ast.ArrayType:
				in = t.Elt
			case *ast.MapType:
				in = t.Value
			}
			if p, ok := in.(*ast.StarExpr); ok {
				in = p.X
			}
			name, isOurs := ours(typ)
			for _, e := range l.Elts {
				pair, keyed := e.(*ast.KeyValueExpr)
				if isOurs && !keyed {
					found.breaks = append(found.breaks, "builds a "+name+" without field names")
					return
				}
				if keyed {
					e = pair.Value
				}
				if inner, ok := e.(*ast.CompositeLit); ok && inner.Type == nil && in != nil {
					literal(inner, in)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if name, ok := ours(n.Fun); ok {
					found.calls = append(found.calls, name)
				}
			case *ast.CompositeLit:
				if n.Type != nil {
					literal(n, n.Type)
				}
			}
			return true
		})
	}
	return found
}

// The outside program calls every function the library exports, so the
// compatibility check builds a caller of each, and does nothing that a
// release may break without breaking its promise.
func TestTheOutsideProgramCallsEverything(t *testing.T) {
	got := usesOf(parseDir(t, "compat/consumer", false))
	for _, name := range niwa.ExportedCalls(t) {
		if !slices.Contains(got.calls, name) {
			t.Errorf("the outside program doesn't call %s", name)
		}
	}
	for _, b := range got.breaks {
		t.Errorf("the outside program %s", b)
	}
	const planted = `package main

import (
	"` + module + `"
	_ "` + module + `/internal/x"
	other "` + module + `"
)

var (
	_ = niwa.A{1}
	_ = &niwa.B{F: 1}
	_ = []niwa.C{{F: 1}, {1}}
	_ = map[string]*niwa.D{"": {1}}
	_ = niwa.E{}
	_ = niwa.Named
)

func main() { niwa.Called(local{1}) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	got = usesOf(map[string]*ast.File{"planted.go": f})
	if !slices.Equal(got.calls, []string{"Called"}) || !slices.Equal(got.breaks, []string{
		`imports "` + module + `/internal/x"`, "imports the library as other",
		"builds a A without field names", "builds a C without field names", "builds a D without field names",
	}) {
		t.Errorf("in a program with each, the test finds %+v", got)
	}
}

// params is the parameters of f's function name, each as its name and type.
func params(f *ast.File, name string) []string {
	var found []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != name {
			continue
		}
		for _, field := range fn.Type.Params.List {
			for _, id := range field.Names {
				found = append(found, fmt.Sprint(id.Name, " ", field.Type))
			}
		}
	}
	return found
}

// CallerStanding takes a root and a claim. Anything else a caller could pass
// in, such as a home, a process or a terminal, could make its answer wider.
func TestCallerStandingTakesARootAndAClaim(t *testing.T) {
	var got []string
	for _, f := range parseDir(t, ".", false) {
		got = append(got, params(f, "CallerStanding")...)
	}
	if want := []string{"workspaceRoot string", "claim Claim"}; !slices.Equal(got, want) {
		t.Errorf("CallerStanding takes %q, want %q", got, want)
	}
}

// platformTags are the build tags that name an operating system or an
// architecture niwa's files are built for.
var platformTags = []string{"linux", "darwin", "windows", "unix", "amd64", "arm64"}

// hostSwitches lists what in the file named path, whose source is src, would
// let a build tag or a test variable of a host program into the code that
// places a caller.
func hostSwitches(t *testing.T, path, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ParseComments|parser.SkipObjectResolution)
	must(t, err)
	var found []string
	for _, group := range f.Comments {
		for _, c := range group.List {
			if c.Pos() > f.Package || !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			must(t, err)
			expr.Eval(func(tag string) bool {
				if !slices.Contains(platformTags, tag) {
					found = append(found, "is built by the tag "+tag)
				}
				return true
			})
		}
	}
	for _, spec := range f.Imports {
		if spec.Path.Value == strconv.Quote(module+"/internal/testhook") {
			found = append(found, "imports internal/testhook")
		}
	}
	return found
}

// No build tag and no test variable reaches the code that places a caller.
// Only niwa's own test build stops the walk of its ancestors.
func TestNoSwitchReachesACallersPlacement(t *testing.T) {
	const installer = "internal/cli/testhook_functional.go"
	var namers []string
	placement := 0
	must(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		path = filepath.ToSlash(path)
		src := string(contents(t, path))
		if strings.Contains(src, "StopAncestryAt") && path != "source_test.go" {
			namers = append(namers, path)
		}
		if strings.HasPrefix(path, "internal/callerplace/") {
			placement++
			for _, s := range hostSwitches(t, path, src) {
				t.Errorf("%s %s", path, s)
			}
		}
		return nil
	}))
	if want := []string{"internal/callerplace/ancestry.go", installer}; placement == 0 || !slices.Equal(namers, want) {
		t.Errorf("among %d files that place a caller and the rest, %q name StopAncestryAt, want its definition and its one caller, %q", placement, namers, want)
	}
	if src := string(contents(t, installer)); !strings.HasPrefix(src, "//go:build niwa_functional\n") {
		t.Errorf("%s isn't built by the tag niwa_functional alone", installer)
	}
	const planted = "//go:build linux && !fast\n\npackage p\n\nimport hook \"" + module + "/internal/testhook\"\n"
	if got := hostSwitches(t, "planted.go", planted); !slices.Equal(got, []string{"is built by the tag fast", "imports internal/testhook"}) {
		t.Errorf("in a file with both, the test finds %q", got)
	}
}
