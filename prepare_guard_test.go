package niwa_test

import (
	"cmp"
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
	"time"
	"unicode/utf8"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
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

// The error of a failed call has the exact path of whatever is left, wherever it
// names it, though a name in it looks like a secret, has two spaces, or has a word
// of a variable's value.
func TestPrepareInstanceNamesWhatStays(t *testing.T) {
	fileRemotes(t)
	w, opts := prepareHere(t)
	t.Setenv("NO_PROXY", "localhost,.planted")
	opts.Env = os.Environ()
	const letters = "AFolder2WithManyLettersInItsLongName"
	check := func(t *testing.T, err error, instance, link string, stay ...string) {
		t.Helper()
		t.Logf("the error: %v", err)
		reasonOf(t, err)
		for what, path := range map[string]string{"folder": instance, "link": link} {
			stays := slices.Contains(stay, what)
			if _, statErr := os.Lstat(path); (statErr == nil) != stays {
				t.Errorf("the %s is there: %v, want %v", what, !stays, stays)
			}
			if strings.Contains(err.Error(), "the "+what+" "+path+" it had made: ") != stays {
				t.Errorf("the error names the %s %s: %v, want %v", what, path, !stays, stays)
			}
			if cleaned := enginebase.Text(path); stays && cleaned != path && strings.Contains(err.Error(), cleaned) {
				t.Errorf("the error also has the %s as %s", what, cleaned)
			}
		}
		if strings.Contains(err.Error(), "NO_PROXY") {
			t.Error("the error has a variable in the place of a folder's name")
		}
	}

	// The errors the workspace's own code gives for a folder and a link that are
	// there, with no create.
	denied := func(path string) error { return &os.PathError{Op: "unlinkat", Path: path, Err: os.ErrPermission} }
	inside := func(instance string) error { return denied(filepath.Join(instance, "all", letters)) }
	// niwa removes nothing through a link in the place of a folder of its own.
	replaced := func(root, instance string) {
		folder := filepath.Dir(filepath.Dir(workspace.HookNiwaLink(root, filepath.Base(instance))))
		must(t, os.Rename(folder, folder+"-moved"))
		must(t, os.Symlink(folder+"-moved", folder))
	}
	kept := func(string) string { return "the removal rule's repository check keeps it" }
	ended, end := context.WithCancel(t.Context())
	end()
	for _, names := range []struct{ name, above, workspace, request string }{
		{"plain", "folder", "work", "fix_it"},
		{"a workspace with a capital", "folder", "MyTeam", "fix_the_login_page_2"},
		{"a long request", "folder", "Work", "make_every_page_of_the_2_sites_load_fast"},
		{"a folder above", "my planted " + letters, "work", "fix_it"},
		{"two spaces", "my  own  folder", "work", "fix_it"},
		{"what looks like a secret", "token: my dir", "work", "fix_it"},
		{"all of them", "token: my  planted " + letters, letters, "fix_the_login_page_2"},
	} {
		for _, c := range []struct {
			name   string
			linked bool
			stay   []string
			fails  func(root, instance string, err error) error
		}{
			{"both kept", true, []string{"folder", "link"}, func(root, instance string, err error) error {
				return workspace.TakeBackInstance(root, instance, true, kept, nil, err)
			}},
			{"a folder with no link kept", false, []string{"folder"}, func(root, instance string, err error) error {
				return workspace.TakeBackInstance(root, instance, true, kept, nil, err)
			}},
			{"a folder that couldn't be removed", true, []string{"folder"}, func(root, instance string, err error) error {
				return workspace.TakeBackInstance(root, instance, true, nil, func() error { return inside(instance) }, err)
			}},
			{"a link that couldn't be removed", true, []string{"link"}, func(root, instance string, err error) error {
				replaced(root, instance)
				return workspace.TakeBackInstance(root, instance, true, nil, func() error { return os.RemoveAll(instance) }, err)
			}},
			{"neither could be removed", true, []string{"folder", "link"}, func(root, instance string, err error) error {
				replaced(root, instance)
				return workspace.TakeBackInstance(root, instance, true, nil, func() error { return inside(instance) }, err)
			}},
			{"a lock that couldn't be taken", true, []string{"folder", "link"}, func(root, instance string, err error) error {
				return workspace.InstanceStayed(root, instance, workspace.LeftoverError{Remove: denied(instance)}, err)
			}},
		} {
			for how, ctx := range map[string]context.Context{"a failure": t.Context(), "a call that was given up": ended} {
				t.Run(names.name+", "+c.name+", "+how, func(t *testing.T) {
					root := filepath.Join(w.base, "stubs", names.above, "root")
					instance := filepath.Join(root, names.workspace+"+"+names.request+"-8e14ddf9")
					link := workspace.HookNiwaLink(root, filepath.Base(instance))
					must(t, os.MkdirAll(instance, 0o700))
					defer func() { must(t, os.RemoveAll(filepath.Join(w.base, "stubs"))) }()
					if c.linked {
						must(t, os.MkdirAll(filepath.Dir(link), 0o700))
						must(t, os.Symlink(w.niwa, link))
					}
					failed := fmt.Errorf("creating the instance: saving its state: %w", denied(filepath.Join(instance, ".niwa", "instance.json")))
					defer niwa.StubPrepare(nil, nil, c.fails(root, instance, failed))()
					o := opts
					o.WorkspaceRoot = root
					_, err := niwa.PrepareInstance(ctx, o)
					check(t, err, instance, link, c.stay...)
				})
			}
		}
	}

	// Creates, with all of those names.
	root := filepath.Join(w.base, "token: my  planted "+letters, "work")
	must(t, os.MkdirAll(filepath.Dir(root), 0o755))
	must(t, os.Rename(w.root, root))
	w.root, opts.WorkspaceRoot, opts.Request.Name = root, root, "Fix the login page 2"
	w.write(t, strings.TrimPrefix(root, w.base+"/")+"/.niwa/workspace.toml", strings.Replace(w.workspace(), `name = "work"`, `name = "MyTeam"`, 1), 0o644)
	const breaksState = "rm \"$i/.niwa/instance.json\" && mkdir \"$i/.niwa/instance.json\"\n"
	closed := func(path string) {
		must(t, os.Chmod(path, 0o500))
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	}
	try := instancelock.TryFunc
	t.Cleanup(func() { instancelock.TryFunc = try })
	for _, c := range []struct {
		name, script string
		last         func(instance, link string) // when all but the last look at the context is done
		stay         []string
	}{
		{"a create that failed, kept", "echo mine > new.go\n" + breaksState, nil, []string{"folder", "link"}},
		{"a create that failed, in the way", "mkdir -p \"$i/closed/in\"; /bin/chmod 500 \"$i/closed\"\n" + breaksState, nil, []string{"folder"}},
		{"given up, in the way", "", func(instance, _ string) { closed(filepath.Join(instance, ".claude")) }, []string{"folder"}},
		{"given up, a link in the way", "", func(_, link string) { closed(filepath.Dir(link)) }, []string{"link"}},
		{"given up, a lock in the way", "", func(instance, _ string) {
			instancelock.TryFunc = func(string, string) (func(), error) { return nil, denied(instance) }
		}, []string{"folder", "link"}},
	} {
		if os.Geteuid() == 0 && strings.HasSuffix(c.name, "in the way") && !strings.Contains(c.name, "lock") {
			continue // no folder is closed to root
		}
		t.Run(c.name, func(t *testing.T) {
			w.setup(t, cmp.Or(c.script, "echo ready\n"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var instance, link string
			marked := 0
			onMarker(t, func() time.Time {
				found, _ := filepath.Glob(filepath.Join(root, "MyTeam+*"))
				if len(found) != 1 {
					t.Fatalf("the workspace has the instances %q", found)
				}
				instance, link = found[0], workspace.HookNiwaLink(root, filepath.Base(found[0]))
				if marked++; marked == 2 && c.last != nil {
					c.last(instance, link)
					cancel()
				}
				return time.Now()
			})
			var err error
			silent(t, func() { _, err = niwa.PrepareInstance(ctx, opts) })
			instancelock.TryFunc = try
			check(t, err, instance, link, c.stay...)
			if errors.Is(err, context.Canceled) != (c.last != nil) {
				t.Errorf("whether the context ended the call isn't in %v", err)
			}
			for _, path := range []string{filepath.Join(instance, ".claude"), filepath.Join(instance, "closed"), filepath.Dir(link)} {
				if isThere(path) {
					must(t, os.Chmod(path, 0o700))
				}
			}
			must(t, os.RemoveAll(instance))
			must(t, os.RemoveAll(filepath.Dir(link)))
		})
	}
}

// What is left is named in full beside a long failure, and what a terminal could
// act on is written so that it can't.
func TestPrepareInstanceWritesThePathOfWhatStays(t *testing.T) {
	long := "/work/" + strings.Repeat("a long  folder/", 60) + "work+a"
	for path, written := range map[string]string{
		"/work/a\x1b[31m b\nc\u202e/work+a": `"/work/a\x1b[31m b\nc\u202e/work+a"`,
		"/work/not\xffutf/work+a":           `"/work/not\xffutf/work+a"`,
		"/work/año \"a\"\u00a0b/work+a":     "/work/año \"a\"\u00a0b/work+a",
		long:                                long,
	} {
		why := errors.New(strings.Repeat("no room in "+path+" ", 5000))
		restore := niwa.StubPrepare(nil, nil, &workspace.LeftoverError{What: "folder", Path: path, Err: why, Remove: why})
		_, err := niwa.PrepareInstance(t.Context(), niwa.PrepareOptions{})
		restore()
		said := err.Error()
		if !strings.Contains(said, "; niwa couldn't remove the folder "+written+" it had made: no room in ") {
			t.Errorf("it doesn't name %s", written)
		}
		if strings.ContainsAny(said, "\x1b\n\u202e") {
			t.Errorf("it holds a control character: %q", said)
		}
		if most := 2*2048 + len(path) + 200; utf8.RuneCountInString(said) > most {
			t.Errorf("it has %d characters, want at most %d", utf8.RuneCountInString(said), most)
		}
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
		opts.WorkspaceRoot = root // this volume tells letter cases apart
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
	const folder, other = "/work/My planted/work/work+a", "/work/an other planted/link"
	records := filepath.Join(base, "my planted records")
	must(t, os.Mkdir(records, 0o755))
	state := filepath.Join(records, "a planted state")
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
		{"joined errors", errors.Join(failed, left(folder, failed), fmt.Errorf("and %w", left(other, failed))), []string{folder, other}},
		{"a home that is a link", fmt.Errorf("asking planted: reading %s/x and %s/x", home, link), []string{"/my planted home/x", "/home/x"}},
		{"a folder for records that isn't there", fmt.Errorf("asking planted: making %s", state), []string{"/my planted records/a NO_PROXY state"}},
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

// A path the caller got wrong can be a whole command with a value in it, so a
// refusal has none of its text when nothing is there: it names the option and the
// folder above that is there. The guard doesn't take such a path for a folder
// either.
func TestPrepareInstanceLeavesOutAPathThatIsNotThere(t *testing.T) {
	w, good := prepareHere(t)
	t.Setenv("GH_TOKEN", "planted-token")
	t.Setenv("HTTPS_PROXY", "http://daniel:planted-word@proxy.example:1")
	good.Env = os.Environ()
	bin := filepath.Join(w.base, "my bin")
	program := filepath.Join(bin, "niwa")
	w.write(t, "my bin/niwa", "#!/bin/sh\n", 0o755)
	open := filepath.Join(w.base, "open")
	must(t, os.Mkdir(open, 0o755))
	must(t, os.Chmod(open, 0o777))
	must(t, os.Symlink(bin, filepath.Join(open, "bin")))
	below := func(option, folder string) string { return option + " (below " + strconv.Quote(folder) + ") " }
	for _, c := range []struct{ name, niwa, root, reason, says string }{
		{"niwa with an argument", program + " --token=planted-token", "", clidoc.ReasonNiwaPathInvalid, below("NiwaPath", bin) + "isn't there"},
		{"niwa with an argument after a space", program + " --token planted-token", "", clidoc.ReasonNiwaPathInvalid, below("NiwaPath", bin) + "isn't there"},
		{"niwa with an argument that has a slash", program + " --proxy http://daniel:planted-word@proxy.example:1", "", clidoc.ReasonNiwaPathInvalid, below("NiwaPath", bin) + "isn't there"},
		{"niwa as if it were a folder", program + "/ planted-token", "", clidoc.ReasonNiwaPathInvalid, below("NiwaPath", bin) + "isn't there"},
		{"niwa through an open folder", filepath.Join(open, "bin/niwa") + " planted-token", "", clidoc.ReasonNiwaPathInvalid, below("NiwaPath", filepath.Join(open, "bin")) + "goes through " + strconv.Quote(open)},
		{"niwa below nothing", "/nothing planted-token/niwa", "", clidoc.ReasonNiwaPathInvalid, "NiwaPath isn't there"},
		{"niwa not absolute", "niwa --token planted-token", "", clidoc.ReasonNiwaPathInvalid, "NiwaPath isn't an absolute path"},
		{"niwa after a variable", "GH_TOKEN=planted-token /bin/niwa", "", clidoc.ReasonNiwaPathInvalid, "NiwaPath isn't an absolute path"},
		{"a root with a value after a space", "", w.root + " planted-token", clidoc.ReasonFolderMissing, below("WorkspaceRoot", w.base) + "doesn't exist"},
		{"a root below a file", "", program + "/ planted-token", clidoc.ReasonConfigUnreadable, below("WorkspaceRoot", bin)},
		{"a root not absolute", "", "work planted-token", clidoc.ReasonRequestInvalid, "WorkspaceRoot isn't an absolute path"},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts := good
			opts.NiwaPath, opts.WorkspaceRoot = cmp.Or(c.niwa, good.NiwaPath), cmp.Or(c.root, good.WorkspaceRoot)
			_, err := niwa.PrepareInstance(t.Context(), opts)
			if reason := reasonOf(t, err); reason != c.reason || !strings.Contains(err.Error(), "niwa: "+c.says) && !strings.Contains(err.Error(), " in "+c.says[:len(c.says)-1]) {
				t.Errorf("the reason is %s, want %s and %q in: %v", reason, c.reason, c.says, err)
			}
			leavesOut(t, err, "planted", "GH_TOKEN", "HTTPS_PROXY", "daniel")

			defer niwa.StubPrepare(nil, nil, fmt.Errorf("running %q and %s in %s", c.niwa, c.niwa, c.root))()
			_, err = niwa.PrepareInstance(t.Context(), opts)
			// The part after a slash is taken for a folder's name, which the guard says.
			if !strings.Contains(c.name, "slash") && !strings.Contains(c.name, "below") && !strings.Contains(c.name, "=") {
				leavesOut(t, err, "planted")
			}
		})
	}
}

// A refused NiwaPath that is there is named whole, and so is the folder it goes
// through. Of one that isn't, the folder above is.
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
		named := "NiwaPath " + strconv.Quote(path)
		if !isThere(path) {
			named = "NiwaPath (below " + strconv.Quote(filepath.Join(w.base, "my planted")) + ")"
		}
		for _, want := range append(says, named) {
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
		must(t, os.MkdirAll(filepath.Dir(in), 0o755))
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
