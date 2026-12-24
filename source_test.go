package niwa_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// library is the packages the library is made of: the exported one and the
// engines behind it. Each is a directory of this module.
var library = []string{".", "internal/enginebase", "internal/githubclient", "internal/launchplan", "internal/launchreg", "internal/provision", "internal/sessionlist"}

// neverSkip is the packages whose tests report a check that can't run
// through checkrun and never skip.
var neverSkip = append([]string{"compat/check", "internal/checkrun", "internal/formatcheck", "internal/formatdef", "internal/modserve", "internal/testutil/fixturews"}, library...)

// parseDir parses dir's Go files, the tests or the rest.
func parseDir(t *testing.T, dir string, tests bool) map[string]*ast.File {
	t.Helper()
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
	return files
}

// processWide lists what in f belongs to the process a caller runs, and not
// to a library in it.
func processWide(f *ast.File) []string {
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "os" && slices.Contains([]string{"Stdout", "Stderr", "Exit", "Executable"}, n.Sel.Name) {
				found = append(found, "os."+n.Sel.Name)
			}
		case *ast.ImportSpec:
			if n.Path.Value == `"os"` && n.Name != nil {
				found = append(found, "os under another name")
			}
			// Its default logger prints to standard error.
			if n.Path.Value == `"log"` {
				found = append(found, "log")
			}
		case *ast.BasicLit:
			if s, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && strings.Contains(s, "NIWA_BIN") {
				found = append(found, "NIWA_BIN")
			}
		}
		return true
	})
	return found
}

// The library never prints for its caller, ends its caller's process or
// looks for a niwa binary.
func TestTheLibraryLeavesTheProcessAlone(t *testing.T) {
	for _, dir := range library {
		files := parseDir(t, dir, false)
		if len(files) == 0 {
			t.Errorf("%s holds no Go file", dir)
		}
		for path, f := range files {
			for _, name := range processWide(f) {
				t.Errorf("%s names %s", path, name)
			}
		}
	}
	const planted = "package p\n\nimport (\n\t\"log\"\n\t\"os\"\n)\n\nfunc f() {\n\tprint(os.Stdout, os.Stderr, os.Getenv(\"NIWA_BIN\"))\n\tos.Executable()\n\tos.Exit(1)\n\tlog.Print()\n}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, 0)
	must(t, err)
	if got := processWide(f); len(got) != 6 {
		t.Errorf("in a file that names all six, the test finds %v", got)
	}
}

// Each seam the library shares with the commands is defined in the package
// that owns it, and nowhere in the command package.
func TestSharedSeamsHaveOneOwner(t *testing.T) {
	owners := map[string]string{
		"HomeDir":            "internal/enginebase",
		"LoadRegistry":       "internal/enginebase",
		"GroupRegistryRoots": "internal/enginebase",
		"DispatchLaunchSpec": "internal/enginebase",
		"State":              "internal/sessionlist",
		// How a worker session is started.
		"ShapeEnv":             "internal/launchplan",
		"AttributeEntries":     "internal/launchplan",
		"RenderSettings":       "internal/launchplan",
		"ResolveModel":         "internal/launchplan",
		"DerivePermissionMode": "internal/launchplan",
		"FilterMCPServerNames": "internal/launchplan",
		"MergeDeclaredPlugins": "internal/launchplan",
		"ResumedHook":          "internal/launchplan",
		"BriefDigest":          "internal/launchplan",
		// The mode a program's session starts in, which is still being decided.
		"ProgramPermissionMode": "internal/launchplan",
		// What niwa keeps about one.
		"NewDispatchID":        "internal/launchreg",
		"NewCallerKey":         "internal/launchreg",
		"WritePending":         "internal/launchreg",
		"RemovePending":        "internal/launchreg",
		"WriteAuthorityRecord": "internal/launchreg",
		"CreateLineageEntry":   "internal/launchreg",
		"LineageEntry":         "internal/launchreg",
		"WriteLaunchRecord":    "internal/launchreg",
		"WriteSessionMapping":  "internal/launchreg",
		// An apply, a clone and a new worktree read this folder, and launchreg
		// and provision import workspace.
		"HookNiwaLink":     "internal/workspace",
		"PreparedHookNiwa": "internal/workspace",
		// The instance it runs in.
		"Instance":                   "internal/provision",
		"Slug":                       "internal/provision",
		"NewToken":                   "internal/provision",
		"InstancePrefix":             "internal/provision",
		"SessionName":                "internal/provision",
		"TakeLock":                   "internal/provision",
		"ConfigureDeveloperHome":     "internal/provision",
		"ConfigurePluginInstall":     "internal/provision",
		"GitHubToken":                "internal/provision",
		"APIURL":                     "internal/githubclient",
		"PrewarmDeclaredPlugins":     "internal/provision",
		"ProvisionedNamesFromConfig": "internal/removalpass",
		"Read":                       "internal/admission",
	}
	// The names they had in the command package, where a second definition
	// would come back.
	before := []string{"userHomeDir", "loadRegistry", "groupRegistryRoots", "dispatchLaunchSpec", "sessionState", "recordStoreRoot",
		"shapeLaunchEnv", "lineageEntries", "renderLaunchSettings", "resolveDispatchModel", "derivePermissionMode",
		"filterMCPServerNames", "mergeDeclaredPlugins", "resumedHookHooks",
		"newDispatchID", "writeDispatchMarker", "removeDispatchMarker", "dispatchPendingMarker",
		"writeAuthorityRecordFunc", "createLineageEntryFunc", "writeLaunchRecordFunc",
		"provisionInstance", "newProvisionApplier", "sanitizeInstanceSlug", "newDispatchToken", "dispatchInstancePrefix",
		"dispatchSessionName", "takeInstanceLockWait", "configureDeveloperHome", "configurePluginAutoInstall",
		"resolveGitHubToken", "checkedGitHubAPIURL", "prewarmDeclaredPlugins", "provisionedNamesFromConfig"}
	for name, owner := range owners {
		if got := count(t, owner, name); got != 1 {
			t.Errorf("%s defines %s %d times, want once", owner, name, got)
		}
	}
	for _, name := range before {
		if got := count(t, "internal/cli", name); got != 0 {
			t.Errorf("internal/cli defines %s, which one of the library's packages owns now", name)
		}
	}
}

// forbiddenImports is what a package may not reach, directly or through
// another, and why.
var forbiddenImports = map[string]map[string]string{
	"internal/launchreg":  {"internal/removalpass": "it reads what launchreg writes"},
	"internal/launchplan": {"internal/cli": "it is the command package"},
	"internal/provision":  {"internal/cli": "it is the command package"},
	"internal/removal":    {"internal/launchreg": "launchreg names removal's files"},
}

// reached is the module's packages that dir's files import, directly or
// through another, with the first importer of each.
func reached(t *testing.T, dir string) map[string]string {
	t.Helper()
	const module = "github.com/tsukumogami/niwa/"
	from := map[string]string{}
	todo := []string{dir}
	for len(todo) > 0 {
		d := todo[0]
		todo = todo[1:]
		for _, f := range parseDir(t, d, false) {
			for _, i := range f.Imports {
				p, err := strconv.Unquote(i.Path.Value)
				must(t, err)
				p, ours := strings.CutPrefix(p, module)
				if _, seen := from[p]; ours && !seen {
					from[p] = d
					todo = append(todo, p)
				}
			}
		}
	}
	return from
}

func TestTheLaunchPackagesImportInOneDirection(t *testing.T) {
	for dir, not := range forbiddenImports {
		from := reached(t, dir)
		if len(from) == 0 {
			t.Errorf("%s imports nothing of this module, so the rule reads the wrong folder", dir)
		}
		for p, why := range not {
			if by, ok := from[p]; ok {
				t.Errorf("%s reaches %s through %s: %s", dir, p, by, why)
			}
		}
	}
	if _, ok := reached(t, "internal/removalpass")["internal/removal"]; !ok {
		t.Error("the walk doesn't find an import that is there")
	}
}

// count is how many times dir's files, tests left out, define name at
// package level.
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

// defined is the functions and variables f defines at package level.
func defined(f *ast.File) []string {
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name.Name)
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
						if d.Tok == token.VAR && id.IsExported() && !strings.HasPrefix(id.Name, "Err") {
							found = append(found, id.Name+" is a variable")
						}
					}
				}
			}
		}
	}
	return found
}

// Every exported struct is this package's own, and a caller reads it or names
// the fields it sets, so a later release can add a field to one.
func TestTheExportedSurfaceCanGrow(t *testing.T) {
	for path, f := range parseDir(t, ".", false) {
		for _, b := range surfaceBreaks(f) {
			t.Errorf("%s: %s", path, b)
		}
	}
	const planted = "package p\n\nimport \"example.com/m/internal/x\"\n\ntype A = x.T\n\ntype I interface{}\n\ntype S struct {\n\tF x.T\n\tkept x.T\n}\n\nvar V int\n\nvar ErrV error\n\nfunc F(x.T) {}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "planted.go", planted, parser.SkipObjectResolution)
	must(t, err)
	want := []string{"A is an alias", "A names x.T", "I is an interface", "S names x.T", "V is a variable", "F names x.T"}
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
