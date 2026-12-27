package gitquiet

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/printer"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestPushStartsNoGitMaintenance pushes to a local repository, whose receiving
// git gets no GIT_CONFIG_COUNT: only the template keeps it from starting a run.
func TestPushStartsNoGitMaintenance(t *testing.T) {
	starts := regexp.MustCompile(`run_command: .*\b(maintenance run|gc) .*--auto`)
	push := func(env []string) string {
		t.Helper()
		root := t.TempDir()
		src, bare, trace := filepath.Join(root, "src"), filepath.Join(root, "bare"), filepath.Join(root, "trace")
		git := func(extra string, args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Env = append(os.Environ(), "HOME="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
				"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
				"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", extra)
			cmd.Env = append(cmd.Env, env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		git("", "init", "-q", "--bare", "-b", "main", bare)
		// A run that does start stays in the foreground, so it has ended before
		// the test's directory goes.
		git("", "-C", bare, "config", "gc.autoDetach", "false")
		git("", "-C", bare, "config", "maintenance.autoDetach", "false")
		git("", "init", "-q", "-b", "main", src)
		git("", "-C", src, "commit", "-q", "--allow-empty", "-m", "one")
		git("GIT_TRACE="+trace, "-C", src, "push", "-q", bare, "main")
		body, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	if got := push(Env()); starts.MatchString(got) {
		t.Errorf("a push started git's maintenance in the repository it went to:\n%s", got)
	}
	bare := slices.DeleteFunc(Env(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_TEMPLATE_DIR=") })
	if got := push(bare); !starts.MatchString(got) {
		t.Errorf("a push without the template started no maintenance, so this test can't see one:\n%s", got)
	}
}

// loudGitExceptions are the places TestEveryHelperKeepsGitQuiet finds that may
// stay, by file and function, each with its reason.
var loudGitExceptions = map[string]string{
	"answers_waits_guide_test.go TestWaitsGuideExampleWorks": "the guide's script starts a stand-in koto and jq",
	"gate_machine_roles_test.go TestGateBindRootDenied":      "command text the gate reads and nothing runs",
	"gate_runs_test.go TestGateHookRunLookupEnvMovesRepo":    "command text the gate reads and nothing runs",
	"review_followup_test.go assertPostGuardBlocks":          "the guard greps the command it's given and runs none",
	"watch_continuation_live_test.go listing":                "starts claude, or a stand-in for it that starts no git",
	"watch_continuation_live_test.go precheckCommand":        "starts claude, or a stand-in for it that starts no git",
	"watch_continuation_live_test.go run":                    "starts claude, or a stand-in for it that starts no git",
	"watch_discard_hook_repro_test.go hookIn":                "the test program itself, which only sleeps",
	"watch_discard_hooks_test.go emptyEnvHookIn":             "/bin/sleep, whose environment has to be empty",
}

// cliTests is internal/cli, whose tests put Env into their whole program's
// environment (git_quiet_test.go there).
const cliTests = "../../cli"

// TestEveryHelperKeepsGitQuiet fails when a test of internal/cli gives a
// process an environment without Env's settings. It's here and not there
// because each test added there moves others between the CI job's parts.
//
// It reads the source, so it doesn't see:
//   - what a shell script does with its environment, beyond the names in
//     droppedSettings;
//   - an environment built in another package, niwa's own code included, or
//     the tests of a package below internal/cli;
//   - variables filtered out of os.Environ() by anything but the GIT_ prefix;
//   - an environment given to a command that came from a call or a parameter,
//     unless it's written out there.
//
// Files behind the live build tag are left out: they start a real Claude Code
// by hand, in an environment made for that.
func TestEveryHelperKeepsGitQuiet(t *testing.T) {
	names, err := filepath.Glob(filepath.Join(cliTests, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatalf("no test file in %s", cliTests)
	}
	sources := map[string]string{}
	for _, name := range names {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sources[filepath.Base(name)] = string(body)
	}
	delete(sources, "git_quiet_test.go") // sets them, and shows a commit without them
	found := loudGits(t, sources)
	for _, f := range found {
		if _, ok := loudGitExceptions[f.place]; !ok {
			t.Errorf("%s:%d (%s): %s", f.file, f.line, f.place, f.why)
		}
	}
	for place := range loudGitExceptions {
		if !slices.ContainsFunc(found, func(f loudGit) bool { return f.place == place }) {
			t.Errorf("loudGitExceptions lists %s, where nothing is found any more: remove it", place)
		}
	}
}

func TestLoudGitsFindsPlantedCases(t *testing.T) {
	const environ = "starts a process with an environment that isn't built on os.Environ()"
	for _, c := range []struct{ name, body, want string }{
		{"an environment of its own", `cmd := exec.Command("git", "commit"); cmd.Env = []string{"HOME=/x"}`, environ},
		{"one in a variable", `env := []string{"HOME=/x"}; cmd := exec.Command("git"); cmd.Env = append(env, "A=b")`, environ},
		{"one in a tuple", `cmd := exec.Command("git"); cmd.Dir, cmd.Env = "/x", []string{"HOME=/x"}`, environ},
		{"one from a helper", `cmd := exec.Command("git"); cmd.Env = bare()`, environ},
		{"one from a parameter", `func(env []string) { cmd := exec.Command("git"); cmd.Env = env }(nil)`, environ},
		{"an append to none", `cmd := exec.Command("git"); cmd.Env = append(cmd.Env, "A=b")`, environ},
		{"a command literal", `cmd := &exec.Cmd{Path: "git", Env: []string{"HOME=/x"}}; _ = cmd`, environ},
		{"a command from elsewhere", `cmd := made(); cmd.Env = []string{"HOME=/x"}`, environ},
		{"its own count", `cmd := exec.Command("git"); cmd.Env = append(os.Environ(), "GIT_CONFIG_COUNT=1")`, "GIT_CONFIG_COUNT"},
		{"its own count, set", `t.Setenv("GIT_CONFIG_COUNT", "1")`, "GIT_CONFIG_COUNT"},
		{"its own first setting", `t.Setenv("GIT_CONFIG_KEY_0", "core.pager")`, "GIT_CONFIG_KEY_0"},
		{"its own template", `t.Setenv("GIT_TEMPLATE_DIR", "/x")`, "GIT_TEMPLATE_DIR"},
		{"a script's own count", "_ = `#!/bin/sh\nGIT_CONFIG_COUNT=1 git commit`", "GIT_CONFIG_COUNT"},
		{"a script with no environment", `exec.Command("sh", "-c", "env -i git commit").Run()`, "env -i"},
		{"git's variables dropped", `strings.HasPrefix(kv, "GIT_")`, `"GIT_"`},
		{"everything cleared", `os.Clearenv()`, "os.Clearenv"},

		{"the test's environment", `cmd := exec.Command("git"); cmd.Dir = "/x"`, ""},
		{"one built on it", `cmd := exec.Command("git"); cmd.Env = append(os.Environ(), "A=b"); cmd.Env = append(cmd.Env, "C=d")`, ""},
		{"one built on it in a variable", `env := os.Environ(); env = append(env, "A=b"); cmd := exec.Command("git"); cmd.Env = env`, ""},
		{"one built on it by a helper", `cmd := exec.Command("git"); cmd.Env = built()`, ""},
		{"a record's variables", `rec.Env = map[string]string{"HOME": "/x"}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "package cli\nfunc bare() []string { return []string{\"HOME=/x\"} }\n" +
				"func built() []string { return append(os.Environ(), \"A=b\") }\n" +
				"func helper() {\n" + c.body + "\n}\n"
			found := loudGits(t, map[string]string{"planted_test.go": src})
			if c.want == "" {
				if len(found) != 0 {
					t.Fatalf("found %+v, want nothing", found)
				}
				return
			}
			if len(found) != 1 || !strings.Contains(found[0].why, c.want) ||
				found[0].place != "planted_test.go helper" || found[0].line < 5 {
				t.Fatalf("found %+v, want one in helper naming %q", found, c.want)
			}
		})
	}
	live := "//go:build live\n\npackage cli\nfunc helper() { os.Clearenv() }\n"
	if found := loudGits(t, map[string]string{"planted_live_test.go": live}); len(found) != 0 {
		t.Errorf("a file behind the live tag gave %+v", found)
	}
}

// loudGit is one place that takes gitquiet's settings from a process.
type loudGit struct {
	file  string
	line  int
	place string // file and function, as loudGitExceptions names it
	why   string
}

// droppedSettings match text that replaces the settings or takes them away.
var droppedSettings = []*regexp.Regexp{
	regexp.MustCompile(`GIT_CONFIG_COUNT`),
	regexp.MustCompile(`^GIT_CONFIG_(KEY|VALUE)_[01]\b`),
	regexp.MustCompile(`^GIT_TEMPLATE_DIR\b`),
	regexp.MustCompile(`\benv -i\b`),
	regexp.MustCompile(`^GIT_(CONFIG_?)?$`),
}

// loudGits returns the places in sources, which are Go files by name, that
// give a process an environment without gitquiet's settings.
func loudGits(t *testing.T, sources map[string]string) []loudGit {
	t.Helper()
	fset := token.NewFileSet()
	s := loudScan{fset: fset, funcs: map[string]*ast.FuncDecl{}}
	files := map[string]*ast.File{}
	for name, src := range sources {
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if needsLiveTag(f) {
			continue
		}
		files[name] = f
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				s.funcs[fn.Name.Name] = fn
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		for _, d := range files[name].Decls {
			place := name
			if fn, ok := d.(*ast.FuncDecl); ok {
				place += " " + fn.Name.Name
			}
			s.scan(name, place, d)
		}
	}
	return s.found
}

// needsLiveTag reports whether f is built only with the live tag.
func needsLiveTag(f *ast.File) bool {
	for _, group := range f.Comments {
		for _, c := range group.List {
			if c.Pos() > f.Package || !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err == nil && !expr.Eval(func(tag string) bool { return tag != "live" }) {
				return true
			}
		}
	}
	return false
}

type loudScan struct {
	fset  *token.FileSet
	funcs map[string]*ast.FuncDecl // the package's test functions, without methods
	found []loudGit
}

// scan adds what it finds in decl.
func (s *loudScan) scan(file, place string, decl ast.Decl) {
	add := func(n ast.Node, format string, args ...any) {
		s.found = append(s.found, loudGit{file, s.fset.Position(n.Pos()).Line, place, fmt.Sprintf(format, args...)})
	}
	const environ = "starts a process with an environment that isn't built on os.Environ(), so a git there runs " +
		"its background maintenance; build on os.Environ() or add gitquiet.Env()"
	given := s.assigned(decl)
	ast.Inspect(decl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				break
			}
			text, err := strconv.Unquote(n.Value)
			if err != nil {
				break
			}
			for _, re := range droppedSettings {
				if m := re.FindString(text); m != "" {
					add(n, "names %q, which takes gitquiet's settings from a git", m)
					break
				}
			}
		case *ast.CallExpr:
			if s.text(n.Fun) == "os.Clearenv" {
				add(n, "calls os.Clearenv, which takes gitquiet's settings from every git after it")
			}
		case *ast.CompositeLit:
			if n.Type == nil || s.text(n.Type) != "exec.Cmd" {
				break
			}
			for _, e := range n.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if ok && s.text(kv.Key) == "Env" && !s.built(kv.Value, given, nil) {
					add(kv, environ)
				}
			}
		case *ast.AssignStmt:
			for i, left := range n.Lhs {
				sel, ok := left.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Env" || len(n.Lhs) != len(n.Rhs) {
					continue
				}
				if !s.isCommand(sel.X, given) && !s.listsVariables(n.Rhs[i]) {
					continue // another type's field
				}
				if !s.built(n.Rhs[i], given, nil) {
					add(left, environ)
				}
			}
		}
		return true
	})
}

// text is e's source.
func (s *loudScan) text(e ast.Node) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, s.fset, e); err != nil {
		return ""
	}
	return b.String()
}

// assigned maps each variable or field decl gives a value, by its source, to
// those values.
func (s *loudScan) assigned(decl ast.Decl) map[string][]ast.Expr {
	out := map[string][]ast.Expr{}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, left := range n.Lhs {
				if len(n.Lhs) == len(n.Rhs) {
					name := s.text(left)
					out[name] = append(out[name], n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if i < len(n.Values) {
					out[name.Name] = append(out[name.Name], n.Values[i])
				}
			}
		}
		return true
	})
	return out
}

// isCommand reports whether e was given a command os/exec made.
func (s *loudScan) isCommand(e ast.Expr, given map[string][]ast.Expr) bool {
	return slices.ContainsFunc(given[s.text(e)], func(v ast.Expr) bool {
		call, ok := v.(*ast.CallExpr)
		return ok && strings.HasPrefix(s.text(call.Fun), "exec.Command")
	})
}

// listsVariables reports whether e holds a []string with a NAME=value in it.
func (s *loudScan) listsVariables(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if ok && lit.Type != nil && s.text(lit.Type) == "[]string" {
			for _, elt := range lit.Elts {
				found = found || strings.Contains(s.text(elt), "=")
			}
		}
		return true
	})
	return found
}

// built reports whether the environment e starts from os.Environ() or holds
// gitquiet's settings. seen holds the names already followed.
func (s *loudScan) built(e ast.Expr, given map[string][]ast.Expr, seen []string) bool {
	if s.callsEnviron(e) {
		return true
	}
	if call, ok := e.(*ast.CallExpr); ok {
		if s.text(call.Fun) == "append" {
			return s.built(call.Args[0], given, seen)
		}
		fn, ok := s.funcs[s.text(call.Fun)]
		return ok && s.callsEnviron(fn)
	}
	name := s.text(e)
	if slices.Contains(seen, name) {
		return true // an append to itself; what it started from decides
	}
	started := false
	for _, v := range given[name] {
		if call, ok := v.(*ast.CallExpr); ok && s.text(call.Fun) == "append" && s.text(call.Args[0]) == name {
			continue
		}
		if !s.built(v, given, append(seen, name)) {
			return false
		}
		started = true
	}
	if sel, ok := e.(*ast.SelectorExpr); ok && !started {
		// What another function made keeps the environment it was given.
		return !s.isCommand(sel.X, given) && sel.Sel.Name == "Env"
	}
	return started
}

// callsEnviron reports whether n calls os.Environ or gitquiet.Env.
func (s *loudScan) callsEnviron(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			name := s.text(call.Fun)
			found = found || name == "os.Environ" || name == "gitquiet.Env"
		}
		return true
	})
	return found
}
