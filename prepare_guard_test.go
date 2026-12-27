package niwa_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// The folder of a LowDiskError is the one that was measured, letter for letter.
// Its message is clean.
func TestPrepareInstanceNamesTheFullDisk(t *testing.T) {
	t.Setenv("GH_TOKEN", "planted-token")
	const folder = "/work/a planted-token\x1b[31m folder"
	defer niwa.StubPrepare(nil, nil, &niwa.LowDiskError{Path: folder, NeededBytes: 1})()
	_, err := niwa.PrepareInstance(t.Context(), niwa.PrepareOptions{})
	var low *niwa.LowDiskError
	if !errors.As(err, &low) || low.Path != folder {
		t.Fatalf("the folder isn't %q: %#v", folder, low)
	}
	for _, said := range []string{err.Error(), low.Error(), (&niwa.LowDiskError{Path: folder}).Error()} {
		if strings.Contains(said, "\x1b") {
			t.Errorf("the message has a terminal's code: %q", said)
		}
	}
	if said := low.Error(); strings.Contains(said, "planted-token") || !strings.Contains(said, "GH_TOKEN") {
		t.Errorf("the message shows a value: %q", said)
	}
}

// A workspace below a folder that has a space, and a word of a variable's value,
// in its name: the error names the folder that is left, and it's there.
func TestPrepareInstanceNamesTheFolderThatIsLeft(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	w.setup(t, "echo mine > new.go\nrm \"$i/.niwa/instance.json\" && mkdir \"$i/.niwa/instance.json\"\n")
	root := filepath.Join(w.base, "my planted", "work")
	must(t, os.MkdirAll(filepath.Dir(root), 0o755))
	must(t, os.Rename(w.root, root))
	t.Setenv("NO_PROXY", "localhost,.planted")
	opts.WorkspaceRoot = root
	opts.Env = os.Environ()
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(t.Context(), opts) })
	reasonOf(t, err)
	left, _ := filepath.Glob(filepath.Join(root, "work+*"))
	if len(left) != 1 || !strings.Contains(err.Error(), left[0]) || strings.Contains(err.Error(), "NO_PROXY") {
		t.Errorf("%q is left, and the error says: %v", left, err)
	}
}

// The error names the folder that is left as it is on disk, where the caller
// wrote its root in another letter case.
func TestPrepareInstanceNamesTheFolderInItsLetterCase(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	w.setup(t, "echo mine > new.go\nrm \"$i/.niwa/instance.json\" && mkdir \"$i/.niwa/instance.json\"\n")
	root := filepath.Join(w.base, "My planted", "work")
	must(t, os.MkdirAll(filepath.Dir(root), 0o755))
	must(t, os.Rename(w.root, root))
	t.Setenv("NO_PROXY", "localhost,.planted")
	opts.WorkspaceRoot = filepath.Join(w.base, "my planted", "work")
	opts.Env = os.Environ()
	if !isThere(opts.WorkspaceRoot) {
		t.Log("this volume tells letter cases apart, so no root has two; TestPrepareInstanceNamesFoldersItWasNotGiven has the same without one")
		return
	}
	var err error
	silent(t, func() { _, err = niwa.PrepareInstance(t.Context(), opts) })
	reasonOf(t, err)
	left, _ := filepath.Glob(filepath.Join(root, "work+*"))
	if len(left) != 1 || !strings.Contains(err.Error(), left[0]) || strings.Contains(err.Error(), "NO_PROXY") {
		t.Errorf("%q is left, and the error says: %v", left, err)
	}
}

// An error names what is left, and a folder a link of the caller's leads to, as
// they are, though the options hold no such folder. A value beside one goes.
func TestPrepareInstanceNamesFoldersItWasNotGiven(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	home := filepath.Join(base, "my planted home")
	must(t, os.Mkdir(home, 0o755))
	link := filepath.Join(base, "home")
	must(t, os.Symlink(home, link))
	t.Setenv("NO_PROXY", "localhost,.planted")
	const folder, other, state = "/work/My planted/work/work+a", "/work/an other planted/link", "/work/my planted state"
	failed := errors.New("asking planted: it failed")
	left := func(path string, err error) error {
		return &workspace.LeftoverError{What: "folder", Path: path, Err: err, Remove: errors.New("removing " + path)}
	}
	for _, c := range []struct {
		name  string
		err   error
		names []string
	}{
		{"what is left", left(folder, failed), []string{folder}},
		{"one inside another", left(other, fmt.Errorf("again: %w", left(folder, failed))), []string{folder, other}},
		{"joined errors", errors.Join(failed, left(folder, failed), fmt.Errorf("and %w", left(other, failed))), []string{folder}},
		{"a home that is a link", fmt.Errorf("asking planted: reading %s/x and %s/x", home, link), []string{"/my planted home/x", "/home/x"}},
		{"a folder for records that isn't there", fmt.Errorf("asking planted: making %s", state), []string{"making " + state}},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer niwa.StubPrepare(nil, nil, c.err)()
			_, err := niwa.PrepareInstance(t.Context(), niwa.PrepareOptions{Env: []string{"HOME=" + link, "XDG_STATE_HOME=" + state}})
			reasonOf(t, err)
			for _, name := range c.names {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("it doesn't name %s: %v", name, err)
				}
			}
			if !strings.Contains(err.Error(), "asking NO_PROXY:") {
				t.Errorf("a value beside a folder is shown: %v", err)
			}
		})
	}
}

// A refused NiwaPath is named whole, and so is the folder it goes through.
func TestPrepareInstanceNamesTheNiwaPath(t *testing.T) {
	w, opts := prepareHere(t)
	t.Setenv("NO_PROXY", "localhost,.planted")
	opts.Env = os.Environ()
	refused := func(t *testing.T, path string, says ...string) {
		t.Helper()
		opts.NiwaPath = path
		_, err := niwa.PrepareInstance(t.Context(), opts)
		if reason := reasonOf(t, err); reason != clidoc.ReasonNiwaPathInvalid {
			t.Errorf("the reason is %s", reason)
		}
		for _, want := range append(says, "NiwaPath "+strconv.Quote(path)) {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("nothing says %s: %v", want, err)
			}
		}
	}
	for name, folder := range map[string]string{
		"short": "bin",
		// The last 80 characters of the path would start inside the name.
		"long": strings.Repeat("x", 80-len("planted//niwa")),
	} {
		in := filepath.Join(w.base, "my planted", folder)
		path := filepath.Join(in, "niwa")
		t.Run(name+", missing", func(t *testing.T) { refused(t, path, "isn't there") })
		t.Run(name+", in a folder everyone can write to", func(t *testing.T) {
			must(t, os.MkdirAll(in, 0o755))
			must(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755))
			must(t, os.Chmod(in, 0o777))
			refused(t, path, "goes through "+strconv.Quote(in))
		})
	}
	t.Run("a folder only a link names", func(t *testing.T) {
		w.write(t, "kept/niwa", "#!/bin/sh\n", 0o755)
		in := filepath.Join(w.base, "an open planted")
		must(t, os.Mkdir(in, 0o755))
		must(t, os.Chmod(in, 0o777))
		must(t, os.Symlink("../kept/niwa", filepath.Join(in, "niwa")))
		must(t, os.Symlink(filepath.Join(in, "niwa"), filepath.Join(w.base, "kept", "link")))
		refused(t, filepath.Join(w.base, "kept", "link"), "goes through "+strconv.Quote(in))
	})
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
