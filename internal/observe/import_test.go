package observe

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The watcher acts on a session only through Config.Unstick, and these tests
// keep it that way at the source: the observe packages may not import code
// that launches, stops, resumes, retasks, destroys or attaches to a session,
// may not run a program except through the runner's allowlisted wrapper, and
// may not signal a process; and the acting function package cli supplies is
// reached in watcher.go and called in actor.go alone.

const modulePath = "github.com/tsukumogami/niwa"

// forbiddenPackages are the niwa packages that act on sessions, workspaces or
// the person's configuration. A path matches when it is one of these or lies
// under one.
var forbiddenPackages = []string{
	"internal/cli",           // every command: dispatch, resume, retask, destroy, reap
	"internal/removalpass",   // the removal pass, which reaps instances
	"internal/instancelock",  // takes an instance's lock
	"internal/workspace",     // creates, applies and destroys instances
	"internal/worktree",      // creates and removes worktrees
	"internal/watch",         // the review watcher, which launches sessions
	"internal/agentplan",     // plans and starts agent work
	"internal/onboard",       // runs setup programs
	"internal/mirror",        // runs git against the host's mirrors
	"internal/gitexclude",    // edits repositories' exclude files
	"internal/guardrail",     // runs checks that call out to the network
	"internal/promptcapture", // drives a terminal
	"internal/claudetrust",   // writes Claude Code's user configuration
	"internal/worktreeguard", // the hook that steers live sessions
	"internal/firstread",     // the hook that refuses a live session's calls
}

// forbiddenCalls are the process-starting and signalling calls, by package
// path, that no observe file may make. The runner reaches the runner binary
// through os/exec alone.
var forbiddenCalls = map[string][]string{
	"os":                    {"StartProcess", "FindProcess"},
	"syscall":               {"Kill", "Tgkill", "Exec", "ForkExec", "StartProcess"},
	"golang.org/x/sys/unix": {"Kill", "Tgkill", "Tkill", "Exec", "Killpg"},
}

// forbiddenMethods are method names whose call is a signal to a process. No
// observe file calls them on anything: a watcher that needs to signal has
// stopped being an observer.
var forbiddenMethods = []string{"Kill", "Signal"}

// execAllowedIn is the one observe directory, relative to the observe
// package, that may import os/exec.
const execAllowedIn = "runner"

// isForbidden reports which forbidden package path p is or lies under.
func isForbidden(p string) (string, bool) {
	rel, ok := strings.CutPrefix(p, modulePath+"/")
	if !ok {
		return "", false
	}
	for _, f := range forbiddenPackages {
		if rel == f || strings.HasPrefix(rel, f+"/") {
			return f, true
		}
	}
	return "", false
}

// goFiles parses every .go file directly in dir.
func goFiles(fset *token.FileSet, dir string) ([]*ast.File, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var files []*ast.File
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, f)
		names = append(names, path)
	}
	return files, names, nil
}

func importPaths(f *ast.File) []string {
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err == nil {
			out = append(out, p)
		}
	}
	return out
}

// checkObserveImports checks every Go file under dir, a tree laid out like
// internal/observe, and returns one line per violation, each naming the
// package and the import or call. repoRoot is the module root, used to follow
// the niwa packages the tree imports: a package it may import is checked for
// importing a forbidden one, so a forbidden package can't be reached through
// an allowed one. Build tags are ignored, so every file counts.
func checkObserveImports(dir, repoRoot string) ([]string, error) {
	fset := token.NewFileSet()
	var violations []string
	niwaImports := map[string]string{} // niwa import -> the observe package that imports it
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != dir && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		pkg := "observe"
		if rel != "." {
			pkg = "observe/" + rel
		}
		files, _, err := goFiles(fset, path)
		if err != nil {
			return err
		}
		for _, f := range files {
			local := map[string]string{} // the name a file uses -> package path
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					continue
				}
				if f, ok := isForbidden(p); ok {
					violations = append(violations, fmt.Sprintf("package %s imports %s, which lies in %s", pkg, p, f))
				}
				if p == "os/exec" && rel != execAllowedIn {
					violations = append(violations, fmt.Sprintf("package %s imports os/exec; only observe/%s may run a program", pkg, execAllowedIn))
				}
				if strings.HasPrefix(p, modulePath+"/") && !strings.HasPrefix(p, modulePath+"/internal/observe") {
					if _, seen := niwaImports[p]; !seen {
						niwaImports[p] = pkg
					}
				}
				n := p[strings.LastIndex(p, "/")+1:]
				if imp.Name != nil {
					n = imp.Name.Name
				}
				local[n] = p
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok {
					if p, ok := local[id.Name]; ok {
						for _, fn := range forbiddenCalls[p] {
							if sel.Sel.Name == fn {
								violations = append(violations, fmt.Sprintf("package %s calls %s.%s, which starts or signals a process", pkg, p, fn))
							}
						}
						return true
					}
				}
				for _, m := range forbiddenMethods {
					if sel.Sel.Name == m {
						violations = append(violations, fmt.Sprintf("package %s calls a %s method at %s, which signals a process", pkg, m, fset.Position(call.Pos())))
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Follow every niwa package the tree imports, and everything those
	// import, looking for a forbidden one.
	type hop struct{ path, via string }
	queue := make([]hop, 0, len(niwaImports))
	for p, from := range niwaImports {
		if _, bad := isForbidden(p); !bad {
			queue = append(queue, hop{p, "package " + from + " imports " + p})
		}
	}
	sort.Slice(queue, func(i, j int) bool { return queue[i].path < queue[j].path })
	visited := map[string]bool{}
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		if visited[h.path] {
			continue
		}
		visited[h.path] = true
		pkgDir := filepath.Join(repoRoot, filepath.FromSlash(strings.TrimPrefix(h.path, modulePath+"/")))
		files, names, err := goFiles(fset, pkgDir)
		if err != nil {
			return nil, fmt.Errorf("following %s: %w", h.via, err)
		}
		var next []string
		for i, f := range files {
			if strings.HasSuffix(names[i], "_test.go") {
				continue
			}
			for _, p := range importPaths(f) {
				if !strings.HasPrefix(p, modulePath+"/") {
					continue
				}
				if f, bad := isForbidden(p); bad {
					violations = append(violations, fmt.Sprintf("%s, which imports %s, which lies in %s", h.via, p, f))
					continue
				}
				next = append(next, p)
			}
		}
		sort.Strings(next)
		for _, p := range next {
			if !visited[p] {
				queue = append(queue, hop{p, h.via + ", which imports " + p})
			}
		}
	}
	sort.Strings(violations)
	return dedupe(violations), nil
}

func dedupe(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func TestObserveActsOnNoSession(t *testing.T) {
	violations, err := checkObserveImports(".", filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range violations {
		t.Error(v)
	}
}

// writeTree writes files, keyed by slash path, under a new temporary
// directory and returns it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestImportCheckerReportsAForbiddenImportByName(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/observe/a.go": "package observe\n\nimport _ \"github.com/tsukumogami/niwa/internal/cli\"\n",
	})
	violations, err := checkObserveImports(filepath.Join(root, "internal", "observe"), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 1 || !strings.Contains(violations[0], "package observe") || !strings.Contains(violations[0], "github.com/tsukumogami/niwa/internal/cli") {
		t.Fatalf("violations = %q", violations)
	}
}

func TestImportCheckerPassesACleanTree(t *testing.T) {
	root := writeTree(t, map[string]string{
		"internal/observe/a.go":        "package observe\n\nimport (\n\t\"fmt\"\n\t\"github.com/tsukumogami/niwa/internal/hostdir\"\n)\n\nvar _ = fmt.Sprint\nvar _ = hostdir.ObserverDir\n",
		"internal/observe/runner/r.go": "package runner\n\nimport \"os/exec\"\n\nvar _ = exec.Command\n",
		"internal/hostdir/h.go":        "package hostdir\n\nimport \"os\"\n\nvar _ = os.Getuid\n",
	})
	violations, err := checkObserveImports(filepath.Join(root, "internal", "observe"), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("a clean tree reported %q", violations)
	}
}

func TestImportCheckerCatchesEachRule(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a package under cli": {
			map[string]string{"internal/observe/a.go": "package observe\n\nimport _ \"github.com/tsukumogami/niwa/internal/cli/sub\"\n"},
			"internal/cli/sub",
		},
		"os/exec outside the runner": {
			map[string]string{"internal/observe/x/a.go": "package x\n\nimport _ \"os/exec\"\n"},
			"package observe/x imports os/exec",
		},
		"a signal": {
			map[string]string{"internal/observe/a.go": "package observe\n\nimport sc \"syscall\"\n\nfunc f() { _ = sc.Kill(1, 9) }\n"},
			"calls syscall.Kill",
		},
		"a process method": {
			map[string]string{"internal/observe/a.go": "package observe\n\nimport \"os\"\n\nfunc f(p *os.Process) { _ = p.Signal(os.Interrupt) }\n"},
			"calls a Signal method",
		},
		"finding a process": {
			map[string]string{"internal/observe/runner/a.go": "package runner\n\nimport \"os\"\n\nfunc f() { os.FindProcess(1) }\n"},
			"calls os.FindProcess",
		},
		"a forbidden package reached through an allowed one": {
			map[string]string{
				"internal/observe/a.go": "package observe\n\nimport _ \"github.com/tsukumogami/niwa/internal/helper\"\n",
				"internal/helper/h.go":  "package helper\n\nimport _ \"github.com/tsukumogami/niwa/internal/watch\"\n",
			},
			"package observe imports github.com/tsukumogami/niwa/internal/helper, which imports github.com/tsukumogami/niwa/internal/watch",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeTree(t, tc.files)
			violations, err := checkObserveImports(filepath.Join(root, "internal", "observe"), root)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != 1 || !strings.Contains(violations[0], tc.want) {
				t.Fatalf("violations = %q, want one containing %q", violations, tc.want)
			}
		})
	}
}

// The acting function is called in one place, the actor's goroutine, and the
// watcher hands it nowhere but to the actor.
func TestOnlyTheActorCallsTheActingFunction(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "Unstick":
				if name != "watcher.go" {
					t.Errorf("%s reaches Config.Unstick", fset.Position(sel.Pos()))
				}
			case "unstick":
				if name != "actor.go" {
					t.Errorf("%s calls the acting function", fset.Position(sel.Pos()))
				}
			}
			return true
		})
	}
}
