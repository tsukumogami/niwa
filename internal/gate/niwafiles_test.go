package gate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// otherFiles are the file names niwa's code holds that it doesn't read in an
// instance's or a workspace root's .niwa: they are in ~/.niwa, in a
// repository, in Claude Code's, Codex's or koto's own directories, or below a
// directory niwaFiles lists.
var otherFiles = []string{
	".claude.json",
	".config.json",
	".credentials.json",
	".mcp.json",
	".state.jsonl",
	"AGENTS.md",
	"AGENTS.override.md",
	"CLAUDE.global.md",
	"CLAUDE.local.md",
	"CLAUDE.md",
	"CLAUDE.overlay.md",
	"SKILL.md",
	"admission.log",
	"armed-check.json",
	"at-login.json",
	"at-login.log",
	"claude-known-marketplaces.lock",
	"config.json",
	"config.toml",
	"coord-merge.sh",
	"corrections.jsonl",
	"credentials.toml",
	"daemon.log",
	"documents.json",
	"entry.json",
	"exclude.lock",
	"forge.json",
	"gate.log",
	"held.json",
	"home-id.json",
	"hooks.json",
	"index.json",
	"installed_plugins.json",
	"kept-files.log",
	"kern.proc.pid",
	"known_marketplaces.json",
	"koto-dispatcher.log",
	"land-merge.sh",
	"ledger-latch.json",
	"log.jsonl",
	"log.lock",
	"managed-settings.json",
	"manifest.json",
	"marketplace.json",
	"merge-exec.sh",
	"mirror.log",
	"need.json",
	"niwa.toml",
	"nvm.sh",
	"o-observer.lock",
	"package.json",
	"pager.log",
	"pass.lock",
	"planted.jsonl",
	"plugin.json",
	"pr.json",
	"prepared.json",
	"protected.json",
	"remote-settings.json",
	"sdkman-init.sh",
	"session-message-acceptance.md",
	"settings.json",
	"settings.local.json",
	"settings.toml",
	"state.json",
	"timeline.jsonl",
	"trust.toml",
	"unattended.log",
	"watch-ledger.json",
	"watch-ledger.lock",
	"watch-pause.json",
	"watch-review-draft.json",
	"watch-review-draft.md",
	"watch-schedule.json",
	"watch-status.json",
	"watch.log",
	"watcher.log",
	"workspace-context.md",
	"workspace-imports.md",
	"workspace-overlay.toml",
	"worktree-imports.md",
}

// runtimeNames are the names niwa's code joins to a .niwa directory that are
// known only at run time, each by its file and the expression, with why
// niwaFiles needs no more for it.
var runtimeNames = map[string]string{
	"internal/cli/create_claim.go Name()":            "the names in the directory that start as the temporary file beside instance.json does",
	"internal/cli/dispatch_launcher.go Sprintf()":    "dispatch-<program>.err and .out",
	"internal/gate/protect.go f":                     "authority.json and workspace.toml",
	"internal/workspace/content.go contentDir":       configured,
	"internal/workspace/hook_secrets_look.go f":      configured,
	"internal/workspace/materialize.go TrimSuffix()": configured,
	"internal/workspace/materialize.go f":            configured,
	"internal/workspace/materialize.go scriptPath":   configured,
	"internal/workspace/materialize.go src":          configured,
	"internal/workspace/state.go Name()":             "the names in the directory that start as the temporary file beside instance.json does",
	"internal/workspace/workspace_context.go script": configured,
	"internal/workspace/worktree_content.go script":  configured,
}

const configured = "a path the workspace's configuration names, which is there already"

var fileShaped = regexp.MustCompile(`^\.?[A-Za-z0-9][A-Za-z0-9._-]*\.(json|jsonl|toml|done|lock|pid|log|err|out|sh|md|key)$`)

// sourceNames reads niwa's own Go files below root, tests and what only they
// and the release checks use left out, and
// returns every name they hold for a file or directory of .niwa: joined, the
// names joined to a path ending in .niwa or to a variable that holds one;
// shaped, every string that is a file's name wherever it is; and unknown, the
// joined names known only at run time, as file and expression.
func sourceNames(t *testing.T, root string) (joined, shaped, unknown map[string][]string) {
	t.Helper()
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if n := d.Name(); rel != "." && (strings.HasPrefix(n, ".") || n == "testdata" || n == "test" || n == "testutil" || n == "compat") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = f
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// consts holds each package's string constants, by directory.
	consts := map[string]map[string]ast.Expr{}
	for rel, f := range files {
		dir := path.Dir(rel)
		if consts[dir] == nil {
			consts[dir] = map[string]ast.Expr{}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if g, ok := n.(*ast.GenDecl); ok && (g.Tok == token.CONST || g.Tok == token.VAR) {
				for _, s := range g.Specs {
					if v, ok := s.(*ast.ValueSpec); ok {
						for i, id := range v.Names {
							if i < len(v.Values) {
								consts[dir][id.Name] = v.Values[i]
							}
						}
					}
				}
			}
			return true
		})
	}
	const module = "github.com/tsukumogami/niwa"
	imports := func(f *ast.File) map[string]string {
		out := map[string]string{}
		for _, im := range f.Imports {
			p, _ := strconv.Unquote(im.Path.Value)
			rest, ok := strings.CutPrefix(p, module)
			if !ok {
				continue
			}
			dir := strings.TrimPrefix(rest, "/")
			if dir == "" {
				dir = "."
			}
			name := path.Base(p)
			if im.Name != nil {
				name = im.Name.Name
			}
			out[name] = dir
		}
		return out
	}
	var value func(e ast.Expr, dir string, im map[string]string, depth int) (string, bool)
	value = func(e ast.Expr, dir string, im map[string]string, depth int) (string, bool) {
		if depth > 8 {
			return "", false
		}
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				s, err := strconv.Unquote(x.Value)
				return s, err == nil
			}
		case *ast.ParenExpr:
			return value(x.X, dir, im, depth+1)
		case *ast.Ident:
			if v, ok := consts[dir][x.Name]; ok {
				return value(v, dir, im, depth+1)
			}
		case *ast.SelectorExpr:
			if pkg, ok := x.X.(*ast.Ident); ok {
				if at, ok := im[pkg.Name]; ok {
					if v, ok := consts[at][x.Sel.Name]; ok {
						return value(v, at, nil, depth+1)
					}
				}
			}
		case *ast.BinaryExpr:
			if x.Op == token.ADD {
				a, okA := value(x.X, dir, im, depth+1)
				b, okB := value(x.Y, dir, im, depth+1)
				return a + b, okA && okB
			}
		}
		return "", false
	}
	text := func(e ast.Expr) string {
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return x.Sel.Name
		case *ast.CallExpr:
			switch f := x.Fun.(type) {
			case *ast.Ident:
				return f.Name + "()"
			case *ast.SelectorExpr:
				return f.Sel.Name + "()"
			}
		}
		return "?"
	}
	isJoin := func(e ast.Expr) (*ast.CallExpr, bool) {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || s.Sel.Name != "Join" {
			return nil, false
		}
		pkg, ok := s.X.(*ast.Ident)
		return c, ok && (pkg.Name == "filepath" || pkg.Name == "path")
	}

	joined, shaped, unknown = map[string][]string{}, map[string][]string{}, map[string][]string{}
	// dirNames are the names, over all files, of variables, fields and
	// functions given a path that ends in .niwa. A parameter usually has the
	// name of what it is given.
	dirNames := map[string]bool{"configDir": true, "ConfigDir": true}
	endsInNiwa := func(e ast.Expr, dir string, im map[string]string) bool {
		c, ok := isJoin(e)
		if !ok || len(c.Args) == 0 || strings.Contains(strings.ToLower(text(c.Args[0])), "home") {
			return false
		}
		v, ok := value(c.Args[len(c.Args)-1], dir, im, 0)
		return ok && path.Base(v) == ".niwa"
	}
	for rel, f := range files {
		dir, im := path.Dir(rel), imports(f)
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, r := range x.Rhs {
					if len(x.Lhs) == len(x.Rhs) && endsInNiwa(r, dir, im) {
						dirNames[text(x.Lhs[i])] = true
					}
				}
			case *ast.KeyValueExpr:
				if endsInNiwa(x.Value, dir, im) {
					dirNames[text(x.Key)] = true
				}
			case *ast.FuncDecl:
				if x.Body == nil {
					return true
				}
				ast.Inspect(x.Body, func(m ast.Node) bool {
					if r, ok := m.(*ast.ReturnStmt); ok {
						for _, e := range r.Results {
							if endsInNiwa(e, dir, im) {
								dirNames[x.Name.Name+"()"] = true
							}
						}
					}
					return true
				})
			}
			return true
		})
	}
	// Names too common to say what they hold.
	for _, n := range []string{"dir", "path", "p", "_", "?", "root"} {
		delete(dirNames, n)
	}

	for rel, f := range files {
		dir, im := path.Dir(rel), imports(f)
		add := func(m map[string][]string, name string, n ast.Node) {
			m[name] = append(m[name], rel+":"+strconv.Itoa(fset.Position(n.Pos()).Line))
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ImportSpec:
				return false
			case *ast.BasicLit:
				if s, ok := value(x, dir, im, 0); ok && !strings.ContainsAny(s, " \n") {
					if after, ok := strings.CutPrefix(s, ".niwa/"); ok && after != "" {
						first, _, _ := strings.Cut(after, "/")
						add(joined, first, x)
					}
				}
				if s, err := strconv.Unquote(x.Value); x.Kind == token.STRING && err == nil && fileShaped.MatchString(path.Base(s)) && !strings.ContainsAny(s, " \n") {
					add(shaped, path.Base(s), x)
				}
			case *ast.CallExpr:
				c, ok := isJoin(x)
				if !ok {
					return true
				}
				for i, a := range c.Args {
					v, known := value(a, dir, im, 0)
					if known {
						// The part of a literal path after .niwa/ is a name too.
						if _, after, ok := strings.Cut("/"+v+"/", "/.niwa/"); ok && after != "" {
							first, _, _ := strings.Cut(after, "/")
							add(joined, first, x)
							continue
						}
						if path.Base(v) != ".niwa" {
							continue
						}
						if i > 0 && strings.Contains(strings.ToLower(text(c.Args[0])), "home") {
							continue
						}
					} else if !dirNames[text(a)] {
						continue
					}
					if i+1 == len(c.Args) {
						continue
					}
					if name, ok := value(c.Args[i+1], dir, im, 0); ok {
						first, _, _ := strings.Cut(name, "/")
						add(joined, first, x)
					} else {
						add(unknown, rel+" "+text(c.Args[i+1]), x)
					}
				}
			}
			return true
		})
	}
	return joined, shaped, unknown
}

// Every name niwa's own code reads or writes in a .niwa directory is one of
// niwaFiles. The names come from the code itself, so a reader added later
// fails here until its file is listed: a name joined to a .niwa path, and any
// file's name at all that neither niwaFiles nor otherFiles has.
func TestNiwaFilesListed(t *testing.T) {
	joined, shaped, unknown := sourceNames(t, filepath.Join("..", ".."))
	listed := func(name string) bool { return isNiwaFile(foldKey(name), true) }
	for name, at := range joined {
		if name != "" && !openNiwaDir(foldKey(name)) && !listed(name) {
			t.Errorf("%s is joined to a .niwa directory and isn't in niwaFiles: %v", name, at)
		}
	}
	for name, at := range shaped {
		if !listed(name) && !slices.Contains(otherFiles, name) {
			t.Errorf("%s is in neither niwaFiles nor otherFiles: %v", name, at)
		}
	}
	for expr, at := range unknown {
		if runtimeNames[expr] == "" {
			t.Errorf("%s is joined to a .niwa directory and known only at run time; say in runtimeNames what it can be: %v", expr, at)
		}
	}
	for _, name := range otherFiles {
		if len(shaped[name]) == 0 {
			t.Errorf("otherFiles has %s, which the code no longer holds", name)
		}
	}
	for expr := range runtimeNames {
		if len(unknown[expr]) == 0 {
			t.Errorf("runtimeNames has %s, which the code no longer holds", expr)
		}
	}
	if len(joined) < 10 || len(shaped) < 50 {
		t.Errorf("read %d joined and %d file names; the reading is broken", len(joined), len(shaped))
	}
}

// The reading finds a new reader however its path is put together.
func TestNiwaFilesReading(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "names", "names.go"), `package names

const Dir = ".niwa"
const File = "by-constant"
`)
	writeFile(t, filepath.Join(root, "reader", "reader.go"), `package reader

import (
	"path/filepath"

	n "github.com/tsukumogami/niwa/names"
)

const rel = ".niwa/by-relative/x"

type t struct{ StateAt string }

func niwaAt(d string) string { return filepath.Join(d, ".niwa") }

func read(d, name string) {
	_ = filepath.Join(d, ".niwa", "by-literal")
	_ = filepath.Join(d, n.Dir, n.File)
	_ = filepath.Join(d, ".niwa/by-one-word")
	_ = filepath.Join(d, rel)
	own := filepath.Join(d, n.Dir)
	_ = filepath.Join(own, "by-variable", "deeper")
	_ = filepath.Join(niwaAt(d), "by-function")
	x := t{StateAt: filepath.Join(d, ".niwa")}
	_ = filepath.Join(x.StateAt, "by-field")
	_ = filepath.Join(own, name)
	_ = d + "/by-hand.json"
	_ = filepath.Join(home(), ".niwa", "of-home")
}
`)
	joined, shaped, unknown := sourceNames(t, root)
	for _, name := range []string{"by-literal", "by-constant", "by-one-word", "by-relative", "by-variable", "by-function", "by-field"} {
		if len(joined[name]) == 0 {
			t.Errorf("%s isn't found; found %v", name, joined)
		}
	}
	if len(joined["of-home"]) != 0 {
		t.Error("a name in ~/.niwa is taken for an instance's")
	}
	if len(shaped["by-hand.json"]) == 0 {
		t.Errorf("by-hand.json isn't found; found %v", shaped)
	}
	if len(unknown["reader/reader.go name"]) == 0 {
		t.Errorf("the run-time name isn't found; found %v", unknown)
	}
}

// Every name of niwaFiles counts where a line can only have strayed into an
// instance's .niwa directory, before the file is there, and rootFiles' too in
// a workspace root's. An ordinary name doesn't, and in an instance's neither
// does a name only the root's has: hooks, env and the like are everyday words.
func TestNiwaFilesCount(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	tree := filepath.Join(inst, ".niwa", "worktrees", "repo-x")
	rootTree := filepath.Join(env.WorkspaceRoot, ".niwa", "worktrees", "repo-x")
	for _, d := range []string{tree, rootTree} {
		writeFile(t, filepath.Join(d, "docs", "a.md"), "")
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	check := func(from, name, want string) {
		t.Helper()
		for _, line := range []string{`cd "$X"; cp x ` + name + `; cd ..`, `for d in a b; do cd "$d"; rm -rf ` + name + `; cd ..; done`} {
			for _, shell := range sedWriteShells {
				if _, both := decideLineDirs(t, line, shell, from, env, b); both.Verdict != want {
					t.Errorf("%s, from %s: %q gives %q (%s), want %q", shell, from, line, both.Verdict, both.Reason, want)
				}
			}
		}
	}
	for name := range niwaFiles {
		check(tree, name, VerdictDeny)
		check(rootTree, name, VerdictDeny)
	}
	for name := range rootFiles {
		want := VerdictNone
		if name == foldKey(".git") {
			want = VerdictDeny // guarded in every directory
		}
		check(tree, name, want)
		check(rootTree, name, VerdictDeny)
	}
	for _, name := range []string{"dispatch-claude.out", "dispatch-codex.err", "instance.json.tmp-1"} {
		check(tree, name, VerdictDeny)
		check(rootTree, name, VerdictDeny)
	}
	for _, name := range []string{"out.o", "main.go", "dist", "build", "dispatch-notes.md", "package.json"} {
		check(tree, name, VerdictNone)
		check(rootTree, name, VerdictNone)
	}
}
