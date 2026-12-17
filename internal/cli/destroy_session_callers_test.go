package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The callers of worktree.DestroySession other than the hook worktree
// sweep, and the contract each keeps.
//
// The failed-hook reconcile (reconcileFailedHookCreate) still keeps the old
// contract: it passes worktree.StdGitInvoker and a remover that runs git
// worktree remove --force through it with its result discarded, and its
// dirty check stays a plain git status --porcelain.
//
// The two destroy functions and the hook teardown don't.
// destroySessionWorktrees, a non-forced destroyOneWorktree and
// teardownHookSession ask the removal rule about the worktree first and
// pass the removal.SweptWorktree it returns as both the git invoker and the
// remover: no git worktree remove runs, a remove the swept remover refuses
// leaves the record active (a destroy returns it to the person; the hook
// logs it and still exits 0), and the dirty check reaches git through the
// swept invoker's filtered environment. teardownHookSession keeps one old
// contract call for a record that can't be read or is already terminal,
// which DestroySession answers with no git call. A forced destroyOneWorktree skips the rule and keeps the old
// contract, with the discarding remover or GoneWorktreeRemover.
//
// Every repository and git wrapper here is under t.TempDir(); nothing
// touches this checkout's own configuration.

// destroyCallerSites are the calls, by file and enclosing function, with
// how many times each calls DestroySession.
var destroyCallerSites = map[string]map[string]int{
	"session_from_hook_cmd.go":    {"reconcileFailedHookCreate": 1, "teardownHookSession": 2},
	"session_lifecycle_cmd.go":    {"destroyOneWorktree": 2},
	"worktree_destroy_resolve.go": {"destroySessionWorktrees": 1},
}

func isSelector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func isStdInvoker(e ast.Expr) bool {
	lit, ok := e.(*ast.CompositeLit)
	return ok && isSelector(lit.Type, "worktree", "StdGitInvoker")
}

// checkOldContract checks a call passes worktree.StdGitInvoker{} and a
// remover that is neither nil, worktreeRemover nor one from removal.
func checkOldContract(t *testing.T, pos token.Position, fn string, call *ast.CallExpr) {
	t.Helper()
	if !isStdInvoker(call.Args[4]) {
		t.Errorf("%s: %s's git invoker is not worktree.StdGitInvoker{}", pos, fn)
	}
	rem := call.Args[5]
	if id, ok := rem.(*ast.Ident); ok && (id.Name == "nil" || id.Name == "worktreeRemover") {
		t.Errorf("%s: %s passes %s as its remover; it keeps the discarded git worktree remove, not the rmtree.go remover", pos, fn, id.Name)
	}
	if sel, ok := rem.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "removal" {
			t.Errorf("%s: %s passes removal.%s as its remover; it keeps the discarded git worktree remove", pos, fn, sel.Sel.Name)
		}
	}
}

// removerAssignments are the values fn assigns to the identifier name.
func removerAssignments(fn *ast.FuncDecl, name string) []ast.Expr {
	var out []ast.Expr
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for i, l := range x.Lhs {
				if isIdent(l, name) && i < len(x.Rhs) {
					out = append(out, x.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			for i, l := range x.Names {
				if l.Name == name && i < len(x.Values) {
					out = append(out, x.Values[i])
				}
			}
		}
		return true
	})
	return out
}

func TestDestroySessionCallers_PassTheirRemovers(t *testing.T) {
	for file, funcs := range destroyCallerSites {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]int{}
		swept, forced := 0, 0
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !isSelector(call.Fun, "worktree", "DestroySession") {
					return true
				}
				found[name]++
				pos := fset.Position(call.Pos())
				if len(call.Args) != 6 {
					t.Errorf("%s: %s calls DestroySession with %d arguments; want six, a remover after the git invoker", pos, name, len(call.Args))
					return true
				}
				switch name {
				case "destroySessionWorktrees":
					if !isIdent(call.Args[4], "swept") || !isIdent(call.Args[5], "swept") {
						t.Errorf("%s: destroySessionWorktrees does not pass the swept worktree as git invoker and remover", pos)
					}
					if !isIdent(call.Args[3], "false") {
						t.Errorf("%s: destroySessionWorktrees passes force %s; want false", pos, exprName(call.Args[3]))
					}
				case "teardownHookSession":
					if isIdent(call.Args[4], "swept") {
						swept++
						if !isIdent(call.Args[5], "swept") {
							t.Errorf("%s: teardownHookSession's swept call does not pass the swept worktree as its remover", pos)
						}
						if !isIdent(call.Args[3], "false") {
							t.Errorf("%s: teardownHookSession's swept call passes force %s; want false", pos, exprName(call.Args[3]))
						}
						return true
					}
					forced++
					checkOldContract(t, pos, name, call)
				case "destroyOneWorktree":
					if isIdent(call.Args[4], "swept") {
						swept++
						if !isIdent(call.Args[5], "swept") {
							t.Errorf("%s: destroyOneWorktree's swept call does not pass the swept worktree as its remover", pos)
						}
						if !isIdent(call.Args[3], "false") {
							t.Errorf("%s: destroyOneWorktree's swept call passes force %s; want false", pos, exprName(call.Args[3]))
						}
						return true
					}
					forced++
					if !isStdInvoker(call.Args[4]) {
						t.Errorf("%s: destroyOneWorktree's forced call's git invoker is not worktree.StdGitInvoker{}", pos)
					}
					if !isIdent(call.Args[5], "remover") {
						t.Errorf("%s: destroyOneWorktree's forced call's remover is not the remover variable", pos)
						return true
					}
					values := removerAssignments(fn, "remover")
					if len(values) == 0 {
						t.Errorf("%s: destroyOneWorktree assigns its remover nothing", pos)
					}
					for _, v := range values {
						lit, ok := v.(*ast.CompositeLit)
						if !ok || !(isSelector(lit.Type, "worktree", "DiscardingGitWorktreeRemover") || isSelector(lit.Type, "worktree", "GoneWorktreeRemover")) {
							t.Errorf("%s: destroyOneWorktree's forced remover may be %s; want the discarding remover or GoneWorktreeRemover", fset.Position(v.Pos()), exprName(v))
						}
					}
				default:
					checkOldContract(t, pos, name, call)
				}
				return true
			})
		}
		for name, want := range funcs {
			if found[name] != want {
				t.Errorf("%s: %s calls worktree.DestroySession %d times, want %d", file, name, found[name], want)
			}
		}
		if (file == "session_lifecycle_cmd.go" || file == "session_from_hook_cmd.go") && (swept != 1 || forced != 1) {
			t.Errorf("%s has %d swept and %d old-contract calls; want one of each", file, swept, forced)
		}
	}
}

// exprName names an expression for a failure message.
func exprName(e ast.Expr) string {
	var b strings.Builder
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprName(x.X) + "." + x.Sel.Name
	case *ast.CompositeLit:
		return exprName(x.Type) + "{}"
	case *ast.UnaryExpr:
		return x.Op.String() + exprName(x.X)
	}
	fmt.Fprintf(&b, "%T", e)
	return b.String()
}

// failingWorktreeRemoveGit puts a git on PATH that logs each call's
// arguments, one line per call, fails git worktree remove without running
// it, and runs the real git for everything else. It returns the log's path.
func failingWorktreeRemoveGit(t *testing.T) string {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	log := filepath.Join(canonicalTempDir(t), "git-calls.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> '%s'
prev=""
for a in "$@"; do
	if [ "$prev" = worktree ] && [ "$a" = remove ]; then
		echo "fatal: worktree remove failed by the test" >&2
		exit 1
	fi
	prev="$a"
done
exec '%s' "$@"
`, log, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func readCallLog(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the git wrapper logged nothing: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func newCallerCmd() (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	var out, errb bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetContext(context.Background())
	return cmd, &out, &errb
}

// destroyCaller runs one of the hook callers against the session st and
// checks what it reports when git worktree remove failed.
type destroyCaller struct {
	name  string
	run   func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (stdout, stderr string, err error)
	check func(t *testing.T, st worktree.SessionLifecycleState, stdout, stderr string, err error)
}

var errCallerCause = errors.New("content install failed in the test")

var destroyCallers = []destroyCaller{
	{
		name: "reconcileFailedHookCreate",
		run: func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (string, string, error) {
			var stderr bytes.Buffer
			err := reconcileFailedHookCreate(&stderr, f.root, st.SessionID, errCallerCause)
			return "", stderr.String(), err
		},
		check: func(t *testing.T, st worktree.SessionLifecycleState, stdout, stderr string, err error) {
			if err == nil || !errors.Is(err, errCallerCause) {
				t.Fatalf("reconcileFailedHookCreate = %v; want the cause wrapped", err)
			}
			if !strings.Contains(err.Error(), "rolled back") || strings.Contains(err.Error(), "rollback incomplete") {
				t.Errorf("reconcileFailedHookCreate = %q; a failed git worktree remove is discarded, so it still says rolled back", err)
			}
		},
	},
}

func findCaller(t *testing.T, name string) destroyCaller {
	t.Helper()
	for _, c := range destroyCallers {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no caller %s", name)
	return destroyCaller{}
}

// runCallerAfterFailedRemove makes a hook worktree, puts the failing git on
// PATH and runs the caller, returning the session, the git call log and the
// caller's output.
func runCallerAfterFailedRemove(t *testing.T, c destroyCaller) (worktree.SessionLifecycleState, []string, string, string, error) {
	t.Helper()
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	st := createViaHook(t, f, "caller-"+strings.ToLower(c.name))
	log := failingWorktreeRemoveGit(t)
	stdout, stderr, err := c.run(t, f, st)

	got, readErr := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if got.Status != worktree.SessionStatusEnded {
		t.Errorf("%s left the record %q after a discarded git worktree remove; want ended", c.name, got.Status)
	}
	return st, readCallLog(t, log), stdout, stderr, err
}

// assertDiscardedRemoveBeforeBranchDelete checks the log holds today's git
// worktree remove --force of the worktree before git branch -d.
func assertDiscardedRemoveBeforeBranchDelete(t *testing.T, name string, st worktree.SessionLifecycleState, lines []string) {
	t.Helper()
	removeAt, branchAt := -1, -1
	for i, line := range lines {
		if removeAt < 0 && strings.Contains(line, "worktree remove --force") && strings.HasSuffix(line, st.WorktreePath) {
			removeAt = i
		}
		if branchAt < 0 && strings.Contains(line, " branch -d ") {
			branchAt = i
		}
	}
	if removeAt < 0 || branchAt < 0 || removeAt > branchAt {
		t.Errorf("%s's git calls %q; want git worktree remove --force %s before git branch -d", name, lines, st.WorktreePath)
	}
}

func testCallerDiscardsAFailedWorktreeRemove(t *testing.T, name string) {
	c := findCaller(t, name)
	st, lines, stdout, stderr, err := runCallerAfterFailedRemove(t, c)
	c.check(t, st, stdout, stderr, err)
	assertDiscardedRemoveBeforeBranchDelete(t, name, st, lines)
}

// A guard: each caller discards a failed git worktree remove today and keeps
// doing so through its remover.
func TestReconcileFailedHookCreate_DiscardsAFailedWorktreeRemove(t *testing.T) {
	testCallerDiscardsAFailedWorktreeRemove(t, "reconcileFailedHookCreate")
}

// A guard: the failed-hook reconcile's dirty check stays git status
// --porcelain with no added flags.
func TestDestroySessionCallers_StatusStaysPlainPorcelain(t *testing.T) {
	for _, c := range destroyCallers {
		t.Run(c.name, func(t *testing.T) {
			st, lines, _, _, _ := runCallerAfterFailedRemove(t, c)
			want := "-C " + st.WorktreePath + " status --porcelain"
			statuses := 0
			for _, line := range lines {
				isStatus := false
				for _, field := range strings.Fields(line) {
					if field == "status" {
						isStatus = true
					}
				}
				if !isStatus {
					continue
				}
				statuses++
				if line != want {
					t.Errorf("%s ran git %q; want git %q", c.name, line, want)
				}
			}
			if statuses == 0 {
				t.Errorf("%s ran no git status; want git %q\ncalls: %q", c.name, want, lines)
			}
		})
	}
}

// sweptCaller runs one of the two destroy functions without --force
// against the session st.
type sweptCaller struct {
	name string
	run  func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (stdout, stderr string, err error)
}

var sweptCallers = []sweptCaller{
	{
		name: "destroyOneWorktree",
		run: func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (string, string, error) {
			sessionDestroyForce = false
			cmd, out, errb := newCallerCmd()
			err := destroyOneWorktree(cmd, f.root, st.SessionID)
			return out.String(), errb.String(), err
		},
	},
	{
		// The hook teardown never fails and prints no "destroyed" line, so
		// its result is read back from the record and the warning it logs
		// for a refused remove: a refusal comes back as an error, and an
		// ended record as the destroy functions' success line.
		name: "teardownHookSession",
		run: func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (string, string, error) {
			var stderr bytes.Buffer
			teardownHookSession(&stderr, f.root, st.SessionID, hookEventWorktreeRemove)
			got, rerr := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if strings.Contains(stderr.String(), "warning: reconciling session") {
				return "", stderr.String(), errors.New(stderr.String())
			}
			if got.Status == worktree.SessionStatusEnded {
				return "session: destroyed " + st.SessionID, stderr.String(), nil
			}
			return "", stderr.String(), errors.New("the record stayed " + string(got.Status))
		},
	},
	{
		name: "destroySessionWorktrees",
		run: func(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) (string, string, error) {
			cmd, out, errb := newCallerCmd()
			err := destroySessionWorktrees(cmd, f.root, workspace.SessionMapping{SessionID: "claude-sid"})
			return out.String(), errb.String(), err
		},
	},
}

// sweptGit puts a git on PATH that logs each call as its GIT_CONFIG_GLOBAL
// value, a bar and its arguments, fails git worktree remove without running
// it, and runs the real git for everything else. With moveRef set, a plain
// status --porcelain (the dirty check, which runs after the verdict and
// before the delete) first makes refs/worktree/moved in the worktree.
func sweptGit(t *testing.T, worktreePath string, moveRef bool) string {
	t.Helper()
	real := realGit(t)
	dir := canonicalTempDir(t)
	log := filepath.Join(canonicalTempDir(t), "git-calls.log")
	move := ""
	if moveRef {
		move = fmt.Sprintf(`plain=""
v2=""
for a in "$@"; do
	[ "$a" = "--porcelain" ] && plain=1
	[ "$a" = "--porcelain=v2" ] && v2=1
done
if [ -n "$plain" ] && [ -z "$v2" ]; then
	env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE '%s' -C '%s' update-ref refs/worktree/moved HEAD
fi
`, real, worktreePath)
	}
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s|%%s\n' "$GIT_CONFIG_GLOBAL" "$*" >> '%s'
prev=""
for a in "$@"; do
	if [ "$prev" = worktree ] && [ "$a" = remove ]; then
		echo "fatal: worktree remove failed by the test" >&2
		exit 1
	fi
	prev="$a"
done
%s
exec '%s' "$@"
`, log, move, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// runSweptCaller makes a hook worktree in a single-instance workspace with
// HOME and the XDG directories under a temporary directory, puts sweptGit
// on PATH and runs the caller.
func runSweptCaller(t *testing.T, c sweptCaller, moveRef bool) (*createFlowFixture, worktree.SessionLifecycleState, []string, string, string, error) {
	t.Helper()
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	isolateHome(t)
	st := createViaHook(t, f, "swept-"+strings.ToLower(c.name))
	log := sweptGit(t, st.WorktreePath, moveRef)
	stdout, stderr, err := c.run(t, f, st)
	return f, st, readCallLog(t, log), stdout, stderr, err
}

// A guard: a non-forced destroy, and the hook teardown, remove the worktree
// with no git worktree remove call, through the swept remover.
func TestDestroySessionCallers_SweptPathRunsNoWorktreeRemove(t *testing.T) {
	for _, c := range sweptCallers {
		t.Run(c.name, func(t *testing.T) {
			f, st, lines, stdout, stderr, err := runSweptCaller(t, c, false)
			if err != nil {
				t.Fatalf("%s = %v\nstderr:\n%s", c.name, err, stderr)
			}
			if want := "session: destroyed " + st.SessionID; !strings.Contains(stdout, want) {
				t.Errorf("%s printed %q; want %q", c.name, stdout, want)
			}
			for _, line := range lines {
				if strings.Contains(line, "worktree remove") {
					t.Errorf("%s ran git %q; want no git worktree remove", c.name, line)
				}
			}
			if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
				t.Errorf("worktree still on disk (stat err %v)", serr)
			}
			got, rerr := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if got.Status != worktree.SessionStatusEnded {
				t.Errorf("record %q; want ended", got.Status)
			}
		})
	}
}

// A guard: a ref moved between the verdict and the delete makes the swept
// remover refuse, and the destroy returns that refusal with the record left
// active and the worktree on disk.
func TestDestroySessionCallers_SweptRemoveRefusal(t *testing.T) {
	for _, c := range sweptCallers {
		t.Run(c.name, func(t *testing.T) {
			f, st, _, _, stderr, err := runSweptCaller(t, c, true)
			if err == nil {
				t.Fatalf("%s succeeded after a ref moved; want the swept remover's refusal returned\nstderr:\n%s", c.name, stderr)
			}
			if !strings.Contains(err.Error()+stderr, "refs/worktree/moved") {
				t.Errorf("%s = %v; want the refusal naming refs/worktree/moved\nstderr:\n%s", c.name, err, stderr)
			}
			got, rerr := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if got.Status != worktree.SessionStatusActive {
				t.Errorf("record %q after a refused remove; want active", got.Status)
			}
			if _, serr := os.Stat(st.WorktreePath); serr != nil {
				t.Errorf("worktree gone after a refused remove: %v", serr)
			}
		})
	}
}

// A guard: the destroy functions' and the hook teardown's dirty check is git status --porcelain
// through the swept invoker's filtered environment, with no --ignored; the
// one other status is the verdict's own.
func TestDestroySessionCallers_SweptStatusStaysPorcelain(t *testing.T) {
	const verdictStatus = "status --porcelain=v2 -z --ignored=matching"
	for _, c := range sweptCallers {
		t.Run(c.name, func(t *testing.T) {
			_, _, lines, _, stderr, err := runSweptCaller(t, c, false)
			if err != nil {
				t.Fatalf("%s = %v\nstderr:\n%s", c.name, err, stderr)
			}
			dirty := 0
			for _, line := range lines {
				env, args, _ := strings.Cut(line, "|")
				fields := strings.Fields(args)
				isStatus := false
				for _, f := range fields {
					if f == "status" {
						isStatus = true
					}
				}
				if !isStatus || strings.Contains(args, verdictStatus) {
					continue
				}
				dirty++
				if env != "/dev/null" {
					t.Errorf("%s's dirty check ran with GIT_CONFIG_GLOBAL=%q; want the swept invoker's /dev/null", c.name, env)
				}
				if !strings.Contains(args, " status --porcelain") || strings.Contains(args, "--porcelain=") {
					t.Errorf("%s's dirty check is git %q; want status --porcelain", c.name, args)
				}
				if strings.Contains(args, "--ignored") {
					t.Errorf("%s's dirty check is git %q; want no --ignored", c.name, args)
				}
			}
			if dirty == 0 {
				t.Errorf("%s ran no dirty check\ncalls: %q", c.name, lines)
			}
		})
	}
}

// A guard: a forced destroyOneWorktree keeps the old contract, a git
// worktree remove --force whose failure is discarded.
func TestDestroyOneWorktree_ForcedDiscardsAFailedWorktreeRemove(t *testing.T) {
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	st := createViaHook(t, f, "caller-forced")
	log := failingWorktreeRemoveGit(t)
	sessionDestroyForce = true
	t.Cleanup(func() { sessionDestroyForce = false })
	cmd, out, errb := newCallerCmd()
	err := destroyOneWorktree(cmd, f.root, st.SessionID)
	var ece *sessionattach.ExitCodeError
	if err != nil && !errors.As(err, &ece) {
		t.Fatalf("destroyOneWorktree --force = %v (stderr %q); a failed git worktree remove is discarded", err, errb.String())
	}
	if err != nil {
		t.Fatalf("destroyOneWorktree --force = %v", err)
	}
	if want := "session: destroyed " + st.SessionID; !strings.Contains(out.String(), want) {
		t.Errorf("destroyOneWorktree printed %q; want %q", out.String(), want)
	}
	// --force deletes the branch regardless of merge status: branch -D.
	lines := readCallLog(t, log)
	removeAt, branchAt := -1, -1
	for i, line := range lines {
		if removeAt < 0 && strings.Contains(line, "worktree remove --force") && strings.HasSuffix(line, st.WorktreePath) {
			removeAt = i
		}
		if branchAt < 0 && strings.Contains(line, " branch -D ") {
			branchAt = i
		}
	}
	if removeAt < 0 || branchAt < 0 || removeAt > branchAt {
		t.Errorf("destroyOneWorktree --force's git calls %q; want git worktree remove --force %s before git branch -D", lines, st.WorktreePath)
	}
}
