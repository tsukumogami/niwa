package niwa_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Whatever niwa's own code puts in an error, a warning or a failed step, the
// caller sees the name of the variable and not its value, in each error of the
// chain, and the errors a caller looks for are still there.
func TestPrepareInstanceGuardsEveryWayOut(t *testing.T) {
	const shown = `asking https://planted-user:planted-pass@planted-host:1/planted-path of "planted-host" for planted-token`
	t.Setenv("NIWA_GITHUB_API_URL", "https://planted-user:planted-pass@planted-host:1/planted-path")
	t.Setenv("GH_TOKEN", "planted-token")
	call := func(ctx context.Context, warnings []string, failures []*childoutput.Failure, err error) (*niwa.PreparedInstance, error) {
		defer niwa.StubPrepare(warnings, failures, err)()
		return niwa.PrepareInstance(ctx, niwa.PrepareOptions{})
	}
	named := func(t *testing.T, text string) {
		t.Helper()
		if !strings.Contains(text, "NIWA_GITHUB_API_URL") || !strings.Contains(text, "GH_TOKEN") {
			t.Errorf("it names no variable: %s", text)
		}
	}
	plain := errors.New(shown)
	step := func() *childoutput.Failure {
		return &childoutput.Failure{Step: "git " + shown, Program: "git " + shown, ExitStatus: 1}
	}

	// The value stands where a long text is cut.
	long := strings.Repeat("a word ", 289) + shown
	inst, err := call(t.Context(), []string{shown, long}, []*childoutput.Failure{step()}, nil)
	must(t, err)
	leavesOut(t, inst, "plant")
	named(t, inst.Warnings[0])
	if len(inst.Warnings) != 2 || len(inst.StepFailures) != 1 {
		t.Fatalf("the call gave %q and %v", inst.Warnings, inst.StepFailures)
	}
	leavesOut(t, inst.StepFailures[0], "plant")
	named(t, inst.StepFailures[0].Step)
	named(t, inst.StepFailures[0].Program)

	ended, end := context.WithCancel(t.Context())
	end()
	late, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	left := &workspace.LeftoverError{What: "folder", Path: "/work/planted-host", Err: fmt.Errorf("creating: %w", plain), Remove: plain}
	is := func(target any) func(error) bool { return func(err error) bool { return errors.As(err, target) } }
	for _, c := range []struct {
		name string
		ctx  context.Context
		err  error
		has  func(error) bool
		says bool // the variables' names are in it
	}{
		{"an error", t.Context(), plain, nil, true},
		{"a chain", t.Context(), fmt.Errorf("creating %s: %w", shown, fmt.Errorf("cloning: %w", plain)), nil, true},
		{"joined errors", t.Context(), errors.Join(plain, fmt.Errorf("and %w", plain)), nil, true},
		{"a refusal", t.Context(), enginebase.Refuse(clidoc.ReasonConfigInvalid, "%s", shown), nil, true},
		{"a step", t.Context(), fmt.Errorf("creating %s: %w", shown, step()), is(new(*niwa.StepError)), true},
		{"a mode", t.Context(), &launchplan.ProgramModeError{Reason: "permission-mode-too-loose", Detail: shown, Allowed: []string{"plan"}}, is(new(*niwa.PermissionModeError)), true},
		{"a mode that isn't one", t.Context(), &launchplan.ProgramModeError{Reason: clidoc.ReasonRequestInvalid, Detail: shown}, nil, true},
		{"a disk", t.Context(), &niwa.LowDiskError{Path: shown}, is(new(*niwa.LowDiskError)), true},
		{"a variable", t.Context(), &niwa.VariableError{Name: shown}, is(new(*niwa.VariableError)), true},
		{"what is left of a call that was given up", ended, left, func(err error) bool { return errors.Is(err, context.Canceled) }, true},
		{"what is left of a call that took too long", late, left, func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }, true},
		{"a call that was given up", ended, plain, func(err error) bool { return errors.Is(err, context.Canceled) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := call(c.ctx, nil, nil, c.err)
			reasonOf(t, err)
			if c.has != nil && !c.has(err) {
				t.Errorf("a caller can't find what it looks for in %v", err)
			}
			eachError(err, func(e error) {
				// The folder that is left has the value as its name.
				text := strings.ReplaceAll(fmt.Sprintf("%v %+v %#v", e, e, e), "/work/planted-host", "the folder")
				if strings.Contains(text, "plant") {
					t.Errorf("%T shows a value: %s", e, text)
				}
			})
			if c.says {
				named(t, err.Error())
			}
			if c.err == error(left) && !strings.Contains(err.Error(), left.Path) {
				t.Errorf("it doesn't name the folder: %v", err)
			}
		})
	}
}

// What PrepareInstance returns is made in one place out of texts that went
// through its clean: no other line of the file puts one in an instance or an
// error, or cleans one without the guard.
func TestPrepareInstanceHasOneWayOut(t *testing.T) {
	files := parseDir(t, ".", false)
	calls := func(n ast.Node, name string) bool {
		c, ok := n.(*ast.CallExpr)
		return ok && asWritten(c.Fun) == name
	}
	for _, d := range files["prepare.go"].Decls {
		fn, _ := d.(*ast.FuncDecl)
		out := fn != nil && fn.Name.Name == "PrepareInstance"
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				switch text := asWritten(n); {
				case text == "enginebase.Text", text == "enginebase.Message":
					t.Errorf("prepare.go uses %s, which the guard isn't in", text)
				case !out && (n.Sel.Name == "Warnings" || n.Sel.Name == "StepFailures") && !strings.HasPrefix(text, "res."):
					t.Errorf("prepare.go has %s outside PrepareInstance", text)
				}
			case *ast.AssignStmt:
				if !out || len(n.Lhs) != 1 {
					break
				}
				to, ok := n.Lhs[0].(*ast.SelectorExpr)
				if !ok {
					break
				}
				call, ok := n.Rhs[0].(*ast.CallExpr)
				if !ok || !calls(call, "append") || len(call.Args) != 2 || !calls(call.Args[1], map[string]string{"Warnings": "text", "StepFailures": "newStepError"}[to.Sel.Name]) {
					t.Errorf("PrepareInstance sets %s from something it didn't clean", to.Sel.Name)
				}
			case *ast.CompositeLit:
				if name := asWritten(n.Type); slices.Contains([]string{"Error", "StepError", "PermissionModeError"}, name) {
					t.Errorf("prepare.go makes a %s; errors.go does, with the guard", name)
				}
			case *ast.ReturnStmt:
				if out && (len(n.Results) != 2 || asWritten(n.Results[0]) == "nil" != calls(n.Results[1], "prepareError")) {
					t.Error("PrepareInstance returns an error that prepareError didn't make")
				}
			}
			return true
		})
	}
	// Of errors.go, the functions of this call clean only with what they get.
	for _, d := range files["errors.go"].Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !slices.Contains([]string{"prepareError", "splitLeft", "typedError", "newStepError"}, fn.Name.Name) {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if calls(n, "enginebase.Text") || calls(n, "enginebase.Message") {
				t.Errorf("%s cleans a text without the guard", fn.Name.Name)
			}
			return true
		})
	}
}
